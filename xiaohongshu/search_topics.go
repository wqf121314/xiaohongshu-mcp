package xiaohongshu

import (
	"context"
	"image"
	"image/draw"
	"image/png"
	"log/slog"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/input"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
	"github.com/xpzouying/xiaohongshu-mcp/humanize"
)

// 占位图的尺寸，竖版 3:4；太小会被小红书拒收
const (
	blankImageWidth  = 900
	blankImageHeight = 1200
)

// SearchTopicsAction 在发布页输入 #关键词，截取页面自己发出的话题搜索结果。
type SearchTopicsAction struct {
	page *rod.Page
}

func NewSearchTopicsAction(page *rod.Page) *SearchTopicsAction {
	return &SearchTopicsAction{page: page}
}

// Search 搜索话题。传一张空白图，让能联想话题的正文框出现；不保存、不发布，输入的内容取完结果后清空。
//
// 不走「文字配图」：它在 2026-12 改成了写卡片的页面，输入 # 不联想话题。
func (a *SearchTopicsAction) Search(ctx context.Context, keyword string) ([]TopicInfo, error) {
	page := a.page.Context(ctx).Timeout(90 * time.Second)

	// rednote 上还没有验证过
	if siteOf(page) == siteRednote {
		return nil, errors.New("rednote 创作平台不支持查话题")
	}

	if _, err := newPublishAction(page, "上传图文"); err != nil {
		return nil, err
	}
	if err := uploadBlankImage(page); err != nil {
		return nil, err
	}
	humanize.Delay(ctx, humanize.AfterNavigate)
	closeFeatureGuide(page)

	editor, err := getContentElement(page, contentElemTimeout)
	if err != nil {
		return nil, err
	}

	topics, searchErr := typeAndCapture(ctx, editor, keyword)

	// 不论搜索成败都清空正文；用独立超时，调用方取消也要清掉
	clearCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := clearEditor(editor.Context(clearCtx), "#"+keyword); err != nil {
		if searchErr != nil {
			logrus.Warnf("搜索话题失败: %v", searchErr)
		}
		return nil, err
	}
	time.Sleep(time.Second) // 技术等待：等页面自动保存跟上清空后的状态

	if searchErr != nil {
		return nil, searchErr
	}
	return topics, nil
}

// uploadBlankImage 上传一张纯白图片：发布页要传了图才出现正文框。
func uploadBlankImage(page *rod.Page) error {
	img := image.NewRGBA(image.Rect(0, 0, blankImageWidth, blankImageHeight))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)

	f, err := os.CreateTemp("", "xhs-blank-*.png")
	if err != nil {
		return errors.Wrap(err, "创建占位图失败")
	}
	defer func() { _ = os.Remove(f.Name()) }()
	err = png.Encode(f, img)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return errors.Wrap(err, "写入占位图失败")
	}
	return errors.Wrap(uploadImages(page, []string{f.Name()}), "上传占位图失败")
}

// typeAndCapture 输入 #关键词，等待页面返回该关键词的话题列表。
func typeAndCapture(ctx context.Context, editor *rod.Element, keyword string) ([]TopicInfo, error) {
	capture := startTopicCapture(editor.Page())
	defer capture.stop()

	if err := humanize.Type(ctx, editor, "#"); err != nil {
		return nil, errors.Wrap(err, "输入#失败")
	}
	time.Sleep(200 * time.Millisecond) // 技术等待：等联想下拉框弹出
	if err := humanize.Type(ctx, editor, keyword); err != nil {
		return nil, errors.Wrap(err, "输入关键词失败")
	}

	topics, err := capture.wait(keyword, 5*time.Second)
	if err != nil {
		return nil, errors.Wrap(err, "没有取到话题搜索结果")
	}
	return topics, nil
}

// clearEditor 清空正文：先全选删除；不成功再按 End 后逐个退格，确认清空。
func clearEditor(editor *rod.Element, typed string) error {
	mod := input.ControlLeft
	if runtime.GOOS == "darwin" {
		mod = input.MetaLeft
	}
	selectAll := func(ka *rod.KeyActions) *rod.KeyActions {
		return ka.Press(mod).Type(input.KeyA).Release(mod).Type(input.Backspace)
	}
	// 兜底只用退格，不依赖编辑器是否支持全选快捷键
	backspaces := func(ka *rod.KeyActions) *rod.KeyActions {
		ka.Type(input.End)
		for i := 0; i < len([]rune(typed))+2; i++ {
			ka.Type(input.Backspace)
		}
		return ka
	}

	for _, keys := range []func(*rod.KeyActions) *rod.KeyActions{selectAll, backspaces} {
		if err := tryClear(editor, keys); err != nil {
			slog.Warn("正文未清空", "err", err)
			continue
		}
		return nil
	}
	return errors.New("清空正文失败，草稿箱里可能留下一篇草稿，请手动删除")
}

// tryClear 按一次键，确认正文为空。
func tryClear(editor *rod.Element, keys func(*rod.KeyActions) *rod.KeyActions) error {
	ka, err := editor.KeyActions()
	if err != nil {
		return err
	}
	if err := keys(ka).Do(); err != nil {
		return err
	}
	time.Sleep(300 * time.Millisecond) // 技术等待：等编辑器更新

	text, err := editor.Text()
	if err != nil {
		return err
	}
	if strings.TrimSpace(text) != "" {
		return errors.Errorf("正文仍有内容: %q", text)
	}
	return nil
}
