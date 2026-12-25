//go:build integration

package xiaohongshu

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/go-rod/rod"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rednote 2026-12 改版后的登录页片段，结构取自真实页面。
// 二维码页一直在 DOM 里，没切到「二维码」标签时只是不可见。
const (
	fixtureRednoteQr = `<div class="xhs-login-tabs">
<button id="xhs-login-phone-tab" role="tab" aria-selected="true">手机号</button>
<button id="xhs-login-qr-tab" role="tab" aria-selected="false"
 onclick="this.setAttribute('aria-selected','true');document.querySelector('.qrcode-img').src='data:image/png;base64,UVJUQUI='">二维码</button></div>
<div id="xhs-login-qr-panel"><div class="code-area"><div class="qrcode force-light">
<img class="qrcode-img" src="data:image/png;base64,TE9HSU4="><div class="status"></div></div></div></div>`

	fixtureRednoteLogin = `<div class="xhs-overseas-login-host"><div class="xhs-third-party-actions">
<button class="xhs-third-party-login-button">使用 Google 账号登录</button>
<button class="xhs-third-party-login-button">使用 Apple 账号登录</button>
<button class="xhs-third-party-login-button" onclick="document.querySelector('.xhs-overseas-login-host').innerHTML=document.querySelector('template').innerHTML">使用手机号或扫码登录</button>
</div></div><template>` + fixtureRednoteQr + `</template>`

	fixtureGuestSidebar = `<div class="main-container"><div class="side-bar-component login-btn"><a id="login-btn" class="login-btn" href="/login">登录</a></div></div>`
	fixtureUserSidebar  = `<div class="main-container"><li class="user side-bar-component"><div class="link-wrapper"><a class="link-wrapper"><span class="channel">我</span></a></div></li></div>`
)

// serveOverseasSite 模拟海外访问：小红书首页跳到 rednote（真实站点是 302，拦截器模拟不了，用脚本跳），侧栏晚一点才画出来。
func serveOverseasSite(t *testing.T, page *rod.Page, sidebar string, sidebarDelay string) {
	t.Helper()
	serveCreatorFixture(t, page, func(h *rod.Hijack) {
		u := h.Request.URL()
		if hasDomain(u.Hostname(), "xiaohongshu.com") {
			h.Response.SetHeader("Content-Type", "text/html; charset=utf-8")
			if u.Path == "/login" { // 登录页不跳走，访客会话晚一点才下发
				h.Response.SetBody(`<!doctype html><script>setTimeout(()=>{document.cookie="web_session=guest; domain=.xiaohongshu.com; path=/; secure"}, 500)</script>`)
				return
			}
			h.Response.SetBody(`<!doctype html><script>location.replace("` + siteRednote.www + `/")</script>`)
			return
		}
		h.Response.SetHeader("Content-Type", "text/html; charset=utf-8")
		body := `<script>setTimeout(()=>{document.body.innerHTML='` + sidebar + `'}, ` + sidebarDelay + `)</script>`
		if u.Path == "/login" {
			body = fixtureRednoteLogin
		}
		h.Response.SetBody(`<!doctype html><meta charset="utf-8"><body>` + body + `</body>`)
	})
}

func TestReadRednoteLoginPageLocal(t *testing.T) {
	b := newSearchFixtureBrowser(t)
	const src = "data:image/png;base64,TE9HSU4="
	withStatus := func(html string) string {
		return strings.Replace(fixtureRednoteQr, `<div class="status"></div>`, `<div class="status">`+html+`</div>`, 1)
	}
	cases := []struct {
		name string
		body string
		want LoginPageState
	}{
		{"等扫码", fixtureRednoteQr, LoginPageState{Stage: StageWaitScan, QrSrc: src}},
		{"已扫码", withStatus(`<button class="status-btn xhs-qr-link">重新扫码</button>`), LoginPageState{Stage: StageScanned, QrSrc: src}},
		{"已过期", withStatus(`<button class="status-desc refresh xhs-qr-link">刷新</button>`), LoginPageState{Stage: StageQrExpired, QrSrc: src, Expired: true}},
		{"已登录", fixtureUserSidebar, LoginPageState{Stage: StageLoggedIn}},
		{"已登录，侧栏收起时没有文字", `<div class="main-container"><li class="user side-bar-component"><div class="link-wrapper"></div></li></div>`, LoginPageState{Stage: StageLoggedIn}},
		{"访客侧栏不算登录", fixtureGuestSidebar, LoginPageState{Stage: StageUnknown}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			page := openLoginFixture(t, b, c.body)

			assert.Equal(t, c.want, NewLogin(page).ReadLoginPage(context.Background()))
		})
	}
}

func TestFetchQrcodeFromRednoteLocal(t *testing.T) {
	page := newSearchFixtureBrowser(t).MustPage()
	serveOverseasSite(t, page, fixtureGuestSidebar, "300")
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	img, loggedIn, err := NewLogin(page).FetchQrcodeImage(ctx)

	require.NoError(t, err)
	assert.False(t, loggedIn)
	assert.Equal(t, "data:image/png;base64,UVJUQUI=", img, "要切到二维码标签后再取码")
	// 扫码后国内账号会转回小红书登录，那时浏览器里没有小红书会话的话，正式会话会被访客会话盖掉
	cks, err := page.Browser().GetCookies()
	require.NoError(t, err)
	assert.True(t, hasSession(cks, siteXiaohongshu), "给出二维码前要先拿到小红书的访客会话")
}

func TestCheckLoginStatusWaitsForSidebarLocal(t *testing.T) {
	b := newSearchFixtureBrowser(t)
	for _, c := range []struct {
		name    string
		sidebar string
		want    bool
	}{
		{"侧栏晚出现也能认出已登录", fixtureUserSidebar, true},
		{"访客侧栏是未登录", fixtureGuestSidebar, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			page := b.MustPage()
			serveOverseasSite(t, page, c.sidebar, "3500")

			got, err := NewLogin(page).CheckLoginStatus(context.Background())

			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}
}
