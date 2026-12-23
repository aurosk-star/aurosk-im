package im

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// OriginMatcher 按 URL 解析匹配 Origin 白名单，支持端口通配符（如 http://localhost:*）。
type OriginMatcher struct {
	rules []originRule
}

type originRule struct {
	scheme   string
	host     string
	hasPort  bool
	port     string
	wildcard bool
}

// NewOriginMatcher 解析白名单配置。非法条目会被跳过并记录在 error 中。
func NewOriginMatcher(whitelist []string) (*OriginMatcher, error) {
	m := &OriginMatcher{}
	var bad []string
	for _, raw := range whitelist {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		rule, err := parseOriginRule(raw)
		if err != nil {
			bad = append(bad, fmt.Sprintf("%s: %v", raw, err))
			continue
		}
		m.rules = append(m.rules, rule)
	}
	if len(bad) > 0 {
		return m, fmt.Errorf("invalid origin whitelist entries: %s", strings.Join(bad, "; "))
	}
	return m, nil
}

func parseOriginRule(raw string) (originRule, error) {
	// 将端口通配符替换为占位端口以便 url.Parse 校验其余结构。
	normalized := raw
	wildcard := false
	if strings.HasSuffix(normalized, ":*") {
		wildcard = true
		normalized = strings.TrimSuffix(normalized, ":*") + ":1"
	}
	u, err := url.Parse(normalized)
	if err != nil {
		return originRule{}, err
	}
	if u.Scheme == "" || u.Host == "" {
		return originRule{}, fmt.Errorf("missing scheme or host")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return originRule{}, fmt.Errorf("origin must not include userinfo, path, query or fragment")
	}
	rule := originRule{
		scheme:   strings.ToLower(u.Scheme),
		host:     strings.ToLower(u.Hostname()),
		wildcard: wildcard,
	}
	port := u.Port()
	if wildcard {
		rule.hasPort = true
		rule.port = "*"
	} else if port != "" {
		if _, err := strconv.Atoi(port); err != nil {
			return originRule{}, fmt.Errorf("invalid port")
		}
		rule.hasPort = true
		rule.port = port
	}
	return rule, nil
}

// Allow 判断 Origin 是否在白名单内。
// Origin 为空（非浏览器客户端）时允许；白名单为空时允许。
func (m *OriginMatcher) Allow(origin string) bool {
	origin = strings.TrimSpace(origin)
	if origin == "" {
		return true
	}
	if m == nil || len(m.rules) == 0 {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port != "" {
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 {
			return false
		}
		// url.Parse 对 "localhost:80.evil.com" 等畸形端口会报错，这里再做一次防护。
		if strings.ContainsAny(port, ".:") {
			return false
		}
	}
	for _, r := range m.rules {
		if r.scheme != scheme || r.host != host {
			continue
		}
		if r.hasPort {
			if r.port == "*" {
				if port != "" {
					return true
				}
				continue
			}
			if port == r.port {
				return true
			}
			continue
		}
		// 规则未指定端口：要求 Origin 也未显式指定端口。
		if port == "" {
			return true
		}
	}
	return false
}
