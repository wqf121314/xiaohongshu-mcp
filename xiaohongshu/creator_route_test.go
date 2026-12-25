package xiaohongshu

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/xpzouying/xiaohongshu-mcp/errors"
)

func TestCreatorPublishRoute(t *testing.T) {
	cases := []struct {
		name, url string
		canUpload bool
		blocked   error
	}{
		{"小红书发布页", "https://creator.xiaohongshu.com/publish/publish?source=official", true, nil},
		{"rednote 发布页", "https://creator.rednote.com/publish/publish?source=official", true, nil},
		{"创作平台登录页", "https://creator.xiaohongshu.com/login?redirectReason=401", false, errors.ErrLoginRequired},
		{"rednote 登录页", "https://www.rednote.com/login", false, errors.ErrLoginRequired},
		{"安全验证页", "https://www.xiaohongshu.com/website-login/captcha", false, errors.ErrVerificationRequired},
		{"主站同路径不算发布页", "https://www.xiaohongshu.com/publish/publish", false, nil},
		{"仿冒域名", "https://creator.rednote.com.example.com/publish/publish", false, nil},
		{"非 https", "http://creator.xiaohongshu.com/publish/publish", false, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			canUpload, blocked := creatorPublishRoute(tc.url)
			require.Equal(t, tc.canUpload, canUpload)
			require.Equal(t, tc.blocked, blocked)
		})
	}
}
