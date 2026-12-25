package xiaohongshu

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
	"github.com/xpzouying/xiaohongshu-mcp/humanize"
)

const (
	// qrcodeTimeout 等登录二维码出现的上限
	qrcodeTimeout = 20 * time.Second
	// openPageTimeout 打开首页、登录页的上限
	openPageTimeout = 20 * time.Second
	// loginStateWait 等侧栏显示登录状态的上限：它要等用户信息接口返回才画出来，页面加载完几秒后才有
	loginStateWait = 10 * time.Second
	// guestSessionWait 等小红书下发访客会话的上限
	guestSessionWait = 10 * time.Second
)

type LoginAction struct {
	page *rod.Page
}

func NewLogin(page *rod.Page) *LoginAction {
	return &LoginAction{page: page}
}

func (a *LoginAction) CheckLoginStatus(ctx context.Context) (bool, error) {
	// 加超时保护：只是查登录态的快速检查，不应无限挂（登录扫码的等待在 Login/WatchLogin 里）
	pp := a.page.Context(ctx).Timeout(30 * time.Second)
	defer pp.CancelTimeout()
	if err := openPage(pp, exploreURL); err != nil {
		return false, err
	}
	return waitLoginState(pp)
}

const exploreURL = "https://www.xiaohongshu.com/explore"

func openPage(page *rod.Page, pageURL string) error {
	pp := page.Timeout(openPageTimeout)
	defer pp.CancelTimeout()
	if err := pp.Navigate(pageURL); err != nil {
		return errors.Wrapf(err, "打开 %s 失败", pageURL)
	}
	return errors.Wrapf(pp.WaitLoad(), "等待 %s 加载失败", pageURL)
}

// waitLoginState 等首页侧栏显示登录状态，返回是否已登录。
// 等到上限还看不出来按未登录处理。
func waitLoginState(page *rod.Page) (bool, error) {
	deadline := time.Now().Add(loginStateWait)
	for {
		loggedIn, _, err := page.Has(loggedInSelector)
		if err != nil {
			return false, errors.Wrap(err, "check login status failed")
		}
		if loggedIn {
			return true, nil
		}
		guest, _, err := page.Has(guestSelector)
		if err != nil {
			return false, errors.Wrap(err, "check login status failed")
		}
		if guest || time.Now().After(deadline) {
			return false, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// CurrentUser 当前登录用户的基础信息。
type CurrentUser struct {
	Nickname string `json:"nickname"`
	UserID   string `json:"userId"`
}

// CurrentUser 从当前页面的 __INITIAL_STATE__ 读取登录用户信息。
// 需在 CheckLoginStatus 之后调用：复用已加载的 explore 页，不做额外导航。
func (a *LoginAction) CurrentUser(ctx context.Context) (*CurrentUser, error) {
	pp := a.page.Context(ctx).Timeout(10 * time.Second)

	res, err := pp.Eval(`() => {
		const u = window.__INITIAL_STATE__ && window.__INITIAL_STATE__.user;
		const info = u && u.userInfo && u.userInfo.value !== undefined ? u.userInfo.value : (u && u.userInfo);
		if (!info || info.guest) return "";
		return JSON.stringify({nickname: info.nickname, userId: info.userId || info.user_id});
	}`)
	if err != nil {
		return nil, errors.Wrap(err, "read current user state failed")
	}

	raw := res.Value.String()
	if raw == "" {
		return nil, errors.New("current user not found in page state")
	}

	var user CurrentUser
	if err := json.Unmarshal([]byte(raw), &user); err != nil {
		return nil, errors.Wrap(err, "unmarshal current user failed")
	}

	return &user, nil
}

func (a *LoginAction) Login(ctx context.Context) error {
	pp := a.page.Context(ctx)

	// 导航到小红书首页，这会触发二维码弹窗
	pp.MustNavigate("https://www.xiaohongshu.com/explore").MustWaitLoad()

	time.Sleep(2 * time.Second)

	if exists, _, _ := pp.Has(loggedInSelector); exists {
		return nil
	}

	pp.MustElement(loggedInSelector)

	return nil
}

func (a *LoginAction) FetchQrcodeImage(ctx context.Context) (string, bool, error) {
	pp := a.page.Context(ctx)

	// 导航到小红书首页，这会触发二维码弹窗
	if err := openPage(pp, exploreURL); err != nil {
		return "", false, err
	}
	loggedIn, err := waitLoginState(pp)
	if err != nil {
		return "", false, err
	}
	if loggedIn {
		return "", true, nil
	}

	// 海外会被跳到 rednote：首页不弹登录框，要去登录页取码
	if info, err := pp.Info(); err == nil && isRednoteURL(info.URL) {
		if err := prepareGuestSession(pp); err != nil {
			logrus.Warnf("没有拿到小红书的访客会话，国内账号扫码后可能登录不上: %v", err)
		}
		if err := openPage(pp, siteRednote.www+"/login"); err != nil {
			return "", false, err
		}
	}

	// 等二维码要有上限：页面结构变了或被拦截时不能一直挂着
	el, err := showLoginQr(pp.Timeout(qrcodeTimeout))
	if err != nil {
		return "", false, errors.Wrap(err, "页面上没有找到登录二维码")
	}
	src, err := el.CancelTimeout().Attribute("src")
	if err != nil {
		return "", false, errors.Wrap(err, "get qrcode src failed")
	}
	if src == nil || len(*src) == 0 {
		return "", false, errors.New("qrcode src is empty")
	}

	return *src, false, nil
}

// prepareGuestSession 打开小红书登录页，等它下发访客会话。
//
// 国内账号扫 rednote 的码后会转回小红书登录页完成登录。那个页面发现浏览器里没有会话时，
// 会同时申请访客会话，常常比登录结果晚到，把刚拿到的正式会话盖掉，首页随即又跳回 rednote。
// 先有了访客会话它就不再申请。
func prepareGuestSession(page *rod.Page) error {
	if err := openPage(page, siteXiaohongshu.www+"/login"); err != nil {
		return err
	}
	deadline := time.Now().Add(guestSessionWait)
	for {
		cks, err := page.Browser().GetCookies()
		if err != nil {
			return errors.Wrap(err, "读取 cookie 失败")
		}
		if hasSession(cks, siteXiaohongshu) {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("等待超时")
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// showLoginQr 让登录二维码显示出来并返回它。
// rednote 登录页先列出 Google、Apple 等方式，要点「使用手机号或扫码登录」，再切到「二维码」标签。
func showLoginQr(pp *rod.Page) (*rod.Element, error) {
	_, err := pp.Race().
		Element(loginQrSelector).
		ElementR("button", loginQrMethodText).Handle(humanize.Click).
		Do()
	if err != nil {
		return nil, err
	}

	el, err := pp.Element(loginQrSelector)
	if err != nil {
		return nil, err
	}
	// 没切过去时二维码在页面上但不可见，过期后点不了刷新
	hasTab, tab, err := pp.Has(loginQrTabSelector)
	if err != nil || !hasTab {
		return el, err
	}
	if selected, err := tab.Attribute("aria-selected"); err == nil && selected != nil && *selected == "true" {
		return el, nil
	}
	if err := humanize.Click(tab); err != nil {
		return nil, errors.Wrap(err, "切换到二维码标签失败")
	}
	return pp.Element(loginQrSelector)
}

// LoginStage 等扫码期间登录页所处的阶段。
type LoginStage string

const (
	StageWaitScan     LoginStage = "wait_scan"    // 等扫登录二维码
	StageScanned      LoginStage = "scanned"      // 已扫码，等手机上确认
	StageQrExpired    LoginStage = "qr_expired"   // 登录二维码过期
	StageRescan       LoginStage = "rescan"       // 安全验证：要用已登录该账号的 App 再扫一张码
	StageVerification LoginStage = "verification" // 安全验证：滑块、短信等，后台浏览器无法完成
	StageLoggedIn     LoginStage = "logged_in"
	StageUnknown      LoginStage = "unknown" // 页面上什么都没认出来，可能正在跳转
	StageStuck        LoginStage = "stuck"   // 一直是 unknown，这次登录没有完成
)

// 登录页上用来判断状态的元素。国内站的登录框在 .login-container 里，
// rednote 2026-12 改版后在 #xhs-login-qr-panel 里，两边二维码和安全验证弹窗的内部结构相同。
const (
	// 侧栏收起时「我」没有文字，只认外层
	loggedInSelector = ".main-container .user .link-wrapper .channel, .main-container .user.side-bar-component"
	// 访客侧栏的「登录」按钮，或国内站首页自动弹出的登录框
	guestSelector = ".side-bar-component.login-btn, .side-bar-component .login-btn, .login-container"

	loginQrSelector      = ".login-container .qrcode-img, #xhs-login-qr-panel .qrcode-img"
	loginScannedSelector = ".login-container .status-btn, #xhs-login-qr-panel .status-btn"                   // 「重新扫码」，已扫码待确认时才有
	loginExpiredSelector = ".login-container .status-desc.refresh, #xhs-login-qr-panel .status-desc.refresh" // 「刷新」，二维码过期时才有
	loginQrTabSelector   = "#xhs-login-qr-tab"
	loginQrMethodText    = "扫码登录|QR code" // 「使用手机号或扫码登录」/「Use phone or QR code」

	// 安全验证（redcaptcha）都挂在 .fe-captcha-app 下；有二维码的是「扫码验证身份」
	captchaSelector        = ".fe-captcha-app"
	captchaQrSelector      = ".fe-captcha-app .qrcode-img"
	captchaScannedSelector = ".fe-captcha-app .qr-scan:not(.cursor-pointer)" // 已扫码 / 验证成功
	captchaExpiredSelector = ".fe-captcha-app .qr-scan.cursor-pointer"       // 过期或绘制失败，点击刷新
)

// LoginPageState 登录页此刻的样子。
type LoginPageState struct {
	Stage   LoginStage
	QrSrc   string // 当前要扫的那张码的 src，用来判断码换没换
	Captcha bool   // 这张码是安全验证的码，不是登录码
	Expired bool   // 这张码已过期，要点刷新才能扫
}

// ReadLoginPage 读取登录页当前状态，只看不点。
func (a *LoginAction) ReadLoginPage(ctx context.Context) LoginPageState {
	pp := a.page.Context(ctx)
	find := func(sel string) *rod.Element {
		ok, el, err := pp.Has(sel)
		if err != nil || !ok {
			return nil
		}
		return el
	}
	srcOf := func(el *rod.Element) string {
		src, err := el.Attribute("src")
		if err != nil || src == nil {
			return ""
		}
		return *src
	}

	if find(loggedInSelector) != nil {
		return LoginPageState{Stage: StageLoggedIn}
	}

	// 安全验证弹窗盖在登录框上面，先看它
	if find(captchaSelector) != nil {
		qr := find(captchaQrSelector)
		if qr == nil {
			return LoginPageState{Stage: StageVerification}
		}
		st := LoginPageState{Stage: StageRescan, QrSrc: srcOf(qr), Captcha: true}
		if find(captchaExpiredSelector) != nil {
			st.Expired = true
		} else if find(captchaScannedSelector) != nil {
			st.Stage = StageScanned
		}
		return st
	}

	qr := find(loginQrSelector)
	if qr == nil {
		return LoginPageState{Stage: StageUnknown}
	}
	st := LoginPageState{Stage: StageWaitScan, QrSrc: srcOf(qr)}
	if find(loginExpiredSelector) != nil {
		st.Stage, st.Expired = StageQrExpired, true
	} else if find(loginScannedSelector) != nil {
		st.Stage = StageScanned
	}
	return st
}

// verifySettle 没有二维码的验证弹窗要持续这么久才算登录风控：
// 扫码验证的码加载出来之前，弹窗里也是空的。
const verifySettle = 3 * time.Second

// WatchLogin 每 500ms 读一次登录页，状态变了就回调。
// 登录成功返回 true；ctx 结束（超时或被新会话取代）返回 false。
func (a *LoginAction) WatchLogin(ctx context.Context, onChange func(LoginPageState)) bool {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	var last LoginPageState
	var verifySince time.Time
	for {
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
			st := a.ReadLoginPage(ctx)
			// ctx 结束时读到的是空页面，不能当成状态变化
			if ctx.Err() != nil {
				return false
			}
			if st.Stage != StageVerification {
				verifySince = time.Time{}
			} else if verifySince.IsZero() {
				verifySince = time.Now()
			}
			if st.Stage == StageVerification && time.Since(verifySince) < verifySettle {
				st = LoginPageState{Stage: StageUnknown}
			}
			if st != last {
				onChange(st)
				last = st
			}
			if st.Stage == StageLoggedIn {
				return true
			}
		}
	}
}

// qrRefreshWait 点刷新后等新码出现的上限
const qrRefreshWait = 10 * time.Second

// RefreshQrcode 当前这张码过期时点刷新，等到新码出现后返回新状态。
func (a *LoginAction) RefreshQrcode(ctx context.Context, old LoginPageState) (LoginPageState, error) {
	sel := loginExpiredSelector
	if old.Captcha {
		sel = captchaExpiredSelector
	}
	// 点击和等新码共用一个上限
	ctx, cancel := context.WithTimeout(ctx, qrRefreshWait)
	defer cancel()

	el, err := a.page.Context(ctx).Sleeper(rod.NotFoundSleeper).Element(sel)
	if err != nil {
		return old, errors.Wrap(err, "没有找到二维码的刷新按钮")
	}
	if err := humanize.Click(el); err != nil {
		return old, errors.Wrap(err, "点击刷新二维码失败")
	}

	for ctx.Err() == nil {
		time.Sleep(500 * time.Millisecond)
		st := a.ReadLoginPage(ctx)
		if st.QrSrc != "" && st.QrSrc != old.QrSrc && !st.Expired {
			return st, nil
		}
	}
	return old, errors.New("刷新后没有等到新的二维码")
}

// QrcodeImage 取当前要扫的那张码，返回 data:image/png;base64 格式。
// src 本身就是 png 时直接用，否则对元素截图。
func (a *LoginAction) QrcodeImage(ctx context.Context, st LoginPageState) (string, error) {
	sel := loginQrSelector
	if st.Captcha {
		sel = captchaQrSelector
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	el, err := a.page.Context(ctx).Sleeper(rod.NotFoundSleeper).Element(sel)
	if err != nil {
		return "", errors.Wrap(err, "页面上没有找到二维码")
	}

	if src, err := el.Attribute("src"); err == nil && src != nil && strings.HasPrefix(*src, pngDataURLPrefix) {
		return *src, nil
	}
	shot, err := el.Screenshot(proto.PageCaptureScreenshotFormatPng, 0)
	if err != nil {
		return "", errors.Wrap(err, "二维码截图失败")
	}
	return pngDataURLPrefix + base64.StdEncoding.EncodeToString(shot), nil
}

const pngDataURLPrefix = "data:image/png;base64,"
