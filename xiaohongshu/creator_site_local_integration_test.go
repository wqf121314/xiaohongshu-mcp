//go:build integration

package xiaohongshu

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
	"github.com/stretchr/testify/require"
)

// serveCreatorFixture 拦截全部请求，只用本地内容应答。
func serveCreatorFixture(t *testing.T, page *rod.Page, reply func(h *rod.Hijack)) {
	t.Helper()
	router := page.HijackRequests()
	router.MustAdd("*", reply)
	go router.Run()
	t.Cleanup(func() { _ = router.Stop() })
}

func TestPublishPageUsesRednoteCreatorLocal(t *testing.T) {
	page := newSearchFixtureBrowser(t).MustPage()
	require.NoError(t, page.SetCookies([]*proto.NetworkCookieParam{{
		Name: "web_session", Value: "fixture", Domain: ".rednote.com", Path: "/", Secure: true,
	}}))
	var host atomic.Value
	serveCreatorFixture(t, page, func(h *rod.Hijack) {
		h.Response.SetHeader("Content-Type", "text/html; charset=utf-8")
		if h.Request.URL().Path == creatorPublishPath {
			host.Store(h.Request.URL().Hostname())
			h.Response.SetBody("<!doctype html><meta charset=utf-8><body>" + creatorUploadAfterLogin())
		}
	})

	_, err := NewPublishImageAction(page.Timeout(8 * time.Second))

	require.NoError(t, err)
	require.Equal(t, "creator.rednote.com", host.Load())
}

func TestCaptureAPIsToleratesTransientLoginLocal(t *testing.T) {
	page := newSearchFixtureBrowser(t).MustPage()
	serveCreatorFixture(t, page, func(h *rod.Hijack) {
		if h.Request.URL().Path == apiAccountBase {
			h.Response.SetHeader("Content-Type", "application/json")
			h.Response.SetBody(`{"success":true,"data":{}}`)
			return
		}
		h.Response.SetHeader("Content-Type", "text/html; charset=utf-8")
		h.Response.SetBody(`<!doctype html><body><script>
history.replaceState(null, '', '/login');
setTimeout(() => {
  history.replaceState(null, '', '` + pathCreatorAccount + `');
  fetch('` + apiAccountBase + `');
}, 1500);
</script>`)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	bodies, err := captureAPIs(ctx, page, siteXiaohongshu.creator+pathCreatorAccount, apiAccountBase)

	require.NoError(t, err)
	require.Contains(t, bodies, apiAccountBase)
}
