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

// 2026-12 的图文发布页：「文字配图」是写卡片的页面，输入 # 不联想话题；
// 传了图才出现能联想话题的正文框。
const fixtureTopicPublishPage = `<!doctype html><meta charset="utf-8"><body>
<div class="creator-tab">上传图文</div>
<div class="upload-content" style="width:300px;height:200px">拖拽图片到此
<button onclick="document.body.innerHTML='<div class=&quot;tiptap ProseMirror&quot; contenteditable=&quot;true&quot; style=&quot;width:300px;height:200px&quot;></div>'">文字配图</button>
<input class="upload-input" type="file" accept=".jpg,.png,.webp"></div>
<script>
document.querySelector('.upload-input').addEventListener('change', async e => {
  const bmp = await createImageBitmap(e.target.files[0]);
  document.body.innerHTML = '<div class="img-preview-area"><div class="pr"></div></div>' +
    '<div class="tiptap ProseMirror" contenteditable="true" style="width:300px;height:200px"></div>';
  window.imageSize = [bmp.width, bmp.height];
  document.querySelector('.ProseMirror').addEventListener('input', ev => {
    const m = ev.target.innerText.match(/#(\S+)/);
    if (m) fetch('/web_api/sns/v1/search/topics', {method: 'POST', body: JSON.stringify({keyword: m[1]})});
  });
});
</script>`

func TestSearchTopicsLocal(t *testing.T) {
	page := newSearchFixtureBrowser(t).MustPage()
	serveCreatorFixture(t, page, func(h *rod.Hijack) {
		if h.Request.Method() == "POST" {
			h.Response.SetHeader("Content-Type", "application/json")
			h.Response.SetBody(`{"success":true,"code":0,"data":{"topics":[{"topic_info_dto":{"name":"奥克兰","view_num":950000000,"discuss_num_desc":"9.5亿次浏览"}}]}}`)
			return
		}
		h.Response.SetHeader("Content-Type", "text/html; charset=utf-8")
		h.Response.SetBody(fixtureTopicPublishPage)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()

	topics, err := NewSearchTopicsAction(page).Search(ctx, "奥克兰")

	require.NoError(t, err)
	assert.Equal(t, []TopicInfo{{Name: "奥克兰", Views: 950000000, ViewsText: "9.5亿次浏览"}}, topics)
	assert.Empty(t, strings.TrimSpace(page.MustElement(".ProseMirror").MustText()), "取完结果要清空正文")
	assert.GreaterOrEqual(t, page.MustEval(`() => Math.min(...window.imageSize)`).Int(), 400, "图片太小会被小红书拒收")
}
