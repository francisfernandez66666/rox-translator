package llm

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestStatusErrorCarriesDomainFields 验证 429 错误对象携带完整调速域标签：
// 端点、模型、限流响应头与 Key 短指纹都要随错误上抛，供自适应调速与排障使用；
// Key 指纹只能是不可逆摘要，绝不能泄漏明文；错误文案保持历史字面量（部署脚本依赖）。
func TestStatusErrorCarriesDomainFields(t *testing.T) {
	hdr := http.Header{}
	hdr.Set("Retry-After", "3")
	hdr.Set("X-RateLimit-Limit", "50")
	hdr.Set("X-RateLimit-Remaining", "0")
	resp := &http.Response{Header: hdr}
	se := statusErrorFromResponse(resp, "https://gw/v1/chat/completions", "deepseek-v4", "sk-abcdefgh-123456", 429, "")

	if se.Code != 429 || se.Endpoint != "https://gw/v1/chat/completions" || se.Model != "deepseek-v4" {
		t.Fatalf("域标签丢失：%+v", se)
	}
	if se.RetryAfter != 3*time.Second {
		t.Fatalf("Retry-After 解析错：%v", se.RetryAfter)
	}
	if se.RateLimitLimit != "50" || se.RateLimitRemain != "0" {
		t.Fatalf("限流读数丢失：%+v", se)
	}
	if se.KeyFingerprint == "" || strings.Contains(se.KeyFingerprint, "abcdefgh-123456") {
		t.Fatalf("Key 指纹必须短且不含明文：%q", se.KeyFingerprint)
	}
	// 错误文案保持历史字面量（排障契约）
	if got := se.Error(); got != "rate_limited: HTTP 429" {
		t.Fatalf("429 文案改变会打断 deploy 脚本：%q", got)
	}
}

// TestParseRetryAfterShapes 验证 Retry-After 头各种形态的解析：
// 秒数合法则转成时长，超过上限钳到 60s；空值/负数/非数字一律视为缺失（返回 0），
// 让调用方回落到指数退避，避免脏响应头把等待设成非法值。
func TestParseRetryAfterShapes(t *testing.T) {
	cases := []struct {
		in   string
		want time.Duration
	}{
		{"", 0},
		{"2", 2 * time.Second},
		{"999", 60 * time.Second},
		{"-1", 0},
		{"garbage", 0},
	}
	for _, c := range cases {
		if got := parseRetryAfter(c.in); got != c.want {
			t.Errorf("parseRetryAfter(%q)=%v, want %v", c.in, got, c.want)
		}
	}
}

// TestStatusErrorAuthStillWorks 守住回归底线：给 StatusError 增加域标签字段后，
// 401 认证失败的语义（Auth 标记与历史错误文案）必须逐字不变，不打断既有排障契约。
func TestStatusErrorAuthStillWorks(t *testing.T) {
	se := statusErrorFromResponse(&http.Response{Header: http.Header{}}, "e", "m", "k", 401, "bad")
	if !se.Auth || !strings.Contains(se.Error(), "api key 无效 (401)") {
		t.Fatalf("401 认证语义回归：%+v / %q", se, se.Error())
	}
}
