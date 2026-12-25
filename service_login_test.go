package main

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/xpzouying/xiaohongshu-mcp/xiaohongshu"
)

// 有扫码会话在等时，查登录状态直接报会话看到的阶段，不另开浏览器。
func TestCheckLoginStatusReportsLiveSession(t *testing.T) {
	s := NewXiaohongshuService()
	seq := s.logins.start(nil, func() {}, time.Minute)
	s.logins.setState(seq, xiaohongshu.LoginPageState{Stage: xiaohongshu.StageRescan, Captcha: true})

	got, err := s.CheckLoginStatus(context.Background())

	require.NoError(t, err)
	assert.Equal(t, &LoginStatusResponse{LoginStage: "rescan"}, got)
}

func TestCheckLoginStatusHints(t *testing.T) {
	cases := []struct {
		stage xiaohongshu.LoginStage
		want  string
	}{
		{xiaohongshu.StageWaitScan, "无需重新获取"},
		{xiaohongshu.StageScanned, "请在手机上确认登录"},
		{xiaohongshu.StageRescan, "需要再扫一次"},
		{xiaohongshu.StageVerification, "登录风控"},
		{xiaohongshu.StageUnknown, "正在跳转"},
	}
	for _, c := range cases {
		t.Run(string(c.stage), func(t *testing.T) {
			svc := NewXiaohongshuService()
			seq := svc.logins.start(nil, func() {}, time.Minute)
			svc.logins.setState(seq, xiaohongshu.LoginPageState{Stage: c.stage})
			app := &AppServer{xiaohongshuService: svc}

			res := app.handleCheckLoginStatus(context.Background())

			require.False(t, res.IsError)
			assert.Contains(t, res.Content[0].Text, c.want)
		})
	}
}

// 扫码后页面一直认不出来，不能永远报「正在跳转」。
func TestLoginSessionStuck(t *testing.T) {
	unknown := xiaohongshu.LoginPageState{Stage: xiaohongshu.StageUnknown}
	s := NewXiaohongshuService()
	seq := s.logins.start(nil, func() {}, time.Minute)
	s.logins.setState(seq, xiaohongshu.LoginPageState{Stage: xiaohongshu.StageScanned})
	s.logins.setState(seq, unknown)
	stage := func() string {
		got, err := s.CheckLoginStatus(context.Background())
		require.NoError(t, err)
		return got.LoginStage
	}

	assert.Equal(t, "unknown", stage(), "刚开始跳转不算卡住")

	s.logins.cur.stageSince = time.Now().Add(-loginStuckAfter - time.Second)
	assert.Equal(t, "stuck", stage())
	_, waiting := s.logins.waiting()
	assert.False(t, waiting, "卡住的会话不再复用，取码要重新开始")

	res := (&AppServer{xiaohongshuService: s}).handleCheckLoginStatus(context.Background())
	assert.Contains(t, res.Content[0].Text, "登录没有完成")

	s.logins.setState(seq, xiaohongshu.LoginPageState{Stage: xiaohongshu.StageWaitScan})
	assert.Equal(t, "wait_scan", stage(), "页面又动了就恢复")
}
