package im

import "testing"

func TestOriginMatcherExactMatch(t *testing.T) {
	m, err := NewOriginMatcher([]string{
		"http://example.com",
		"https://secure.example.com",
	})
	if err != nil {
		t.Fatalf("NewOriginMatcher 失败: %v", err)
	}

	cases := []struct {
		origin string
		want   bool
	}{
		{"http://example.com", true},
		{"http://EXAMPLE.com", true}, // host 大小写不敏感
		{"https://secure.example.com", true},
		{"http://secure.example.com", false}, // scheme 不同
		{"https://example.com", false},       // scheme 不同
		{"http://example.com:8080", false},   // 规则未指定端口，Origin 带端口应拒绝
		{"https://secure.example.com:443", false},
		{"http://example.com/", true},      // 仅根路径允许
		{"http://example.com/path", false}, // 带路径拒绝
		{"http://example.com?x=1", false},  // 带 query 拒绝
		{"http://example.com#frag", false}, // 带 fragment 拒绝
		{"http://user@example.com", false}, // 带 userinfo 拒绝
		{"http://sub.example.com", false},  // 子域名不匹配
	}
	for _, tc := range cases {
		if got := m.Allow(tc.origin); got != tc.want {
			t.Errorf("Allow(%q) = %v, 期望 %v", tc.origin, got, tc.want)
		}
	}
}

func TestOriginMatcherWildcardPort(t *testing.T) {
	m, err := NewOriginMatcher([]string{"http://localhost:*"})
	if err != nil {
		t.Fatalf("NewOriginMatcher 失败: %v", err)
	}

	cases := []struct {
		origin string
		want   bool
	}{
		{"http://localhost:8080", true},
		{"http://localhost:1", true},
		{"http://localhost:65535", true},
		{"http://LOCALHOST:3000", true},
		{"http://localhost:80.evil.com", false}, // 畸形端口
		{"http://localhost", false},             // 无端口，通配符要求必须有端口
		{"https://localhost:8080", false},       // scheme 不同
		{"http://evil.com:8080", false},         // host 不同
		{"http://localhost:0", false},           // 端口越界
		{"http://localhost:99999", false},       // 端口越界
		{"http://localhost:abc", false},         // 非法端口
	}
	for _, tc := range cases {
		if got := m.Allow(tc.origin); got != tc.want {
			t.Errorf("Allow(%q) = %v, 期望 %v", tc.origin, got, tc.want)
		}
	}
}

func TestOriginMatcherExplicitPort(t *testing.T) {
	m, err := NewOriginMatcher([]string{"https://app.example.com:8443"})
	if err != nil {
		t.Fatalf("NewOriginMatcher 失败: %v", err)
	}
	cases := []struct {
		origin string
		want   bool
	}{
		{"https://app.example.com:8443", true},
		{"https://app.example.com", false},      // 缺少端口
		{"https://app.example.com:8444", false}, // 端口不同
		{"http://app.example.com:8443", false},  // scheme 不同
	}
	for _, tc := range cases {
		if got := m.Allow(tc.origin); got != tc.want {
			t.Errorf("Allow(%q) = %v, 期望 %v", tc.origin, got, tc.want)
		}
	}
}

func TestOriginMatcherEmptyOriginAndWhitelist(t *testing.T) {
	// 白名单为空时允许任意 Origin。
	empty, err := NewOriginMatcher(nil)
	if err != nil {
		t.Fatalf("空白名单不应报错: %v", err)
	}
	if !empty.Allow("") {
		t.Error("空 Origin 应允许")
	}
	if !empty.Allow("http://anything.example.com") {
		t.Error("白名单为空时应允许任意 Origin")
	}

	// nil matcher 同样安全放行。
	var nilMatcher *OriginMatcher
	if !nilMatcher.Allow("http://anything.example.com") {
		t.Error("nil matcher 应允许")
	}
	if !nilMatcher.Allow("") {
		t.Error("nil matcher 对空 Origin 应允许")
	}

	// 非空白名单下，空 Origin（非浏览器客户端）仍允许。
	m, err := NewOriginMatcher([]string{"http://allowed.example.com"})
	if err != nil {
		t.Fatalf("NewOriginMatcher 失败: %v", err)
	}
	if !m.Allow("") {
		t.Error("空 Origin 应允许")
	}
	if !m.Allow("   ") {
		t.Error("仅空白 Origin 应允许")
	}
	if !m.Allow("http://allowed.example.com") {
		t.Error("白名单内 Origin 应允许")
	}
	if m.Allow("http://other.example.com") {
		t.Error("白名单外 Origin 应拒绝")
	}
}

func TestOriginMatcherMalformedOrigin(t *testing.T) {
	m, err := NewOriginMatcher([]string{"http://a.example.com"})
	if err != nil {
		t.Fatalf("NewOriginMatcher 失败: %v", err)
	}
	bad := []string{
		"://bad",
		"http://[::1",
		"not a url",
		"a.example.com", // 缺少 scheme
		"http://a.example.com/path",
		"http://a.example.com?x=1",
		"http://a.example.com#frag",
		"http://user:pass@a.example.com",
		"ftp://a.example.com",
		"http://a.example.com:99999",
		"http://a.example.com:0",
		"http://a.example.com:abc",
	}
	for _, origin := range bad {
		if m.Allow(origin) {
			t.Errorf("畸形/非法 Origin %q 应被拒绝", origin)
		}
	}
}

func TestNewOriginMatcherInvalidEntries(t *testing.T) {
	invalid := []string{
		"http://localhost/path",
		"localhost:8080",
		"http://user:pass@localhost",
		"http://localhost?x=1",
		"http://localhost#frag",
		"http://localhost:abc",
		"://bad",
		"http://",
	}
	for _, raw := range invalid {
		if _, err := NewOriginMatcher([]string{raw}); err == nil {
			t.Errorf("非法白名单条目 %q 应返回错误", raw)
		}
	}
}

func TestNewOriginMatcherSkipsBlankAndKeepsValidOnError(t *testing.T) {
	// 空白条目应跳过且不报错。
	m, err := NewOriginMatcher([]string{"", "  ", " http://a.example.com "})
	if err != nil {
		t.Fatalf("空白条目不应导致错误: %v", err)
	}
	if !m.Allow("http://a.example.com") {
		t.Error("合法条目应生效")
	}

	// 混合非法条目时返回错误，但合法条目仍保留。
	m2, err := NewOriginMatcher([]string{"http://a.example.com", "bad-entry"})
	if err == nil {
		t.Fatal("包含非法条目时应返回错误")
	}
	if m2 == nil {
		t.Fatal("即使有非法条目也应返回 matcher")
	}
	if !m2.Allow("http://a.example.com") {
		t.Error("合法条目应仍然生效")
	}
}
