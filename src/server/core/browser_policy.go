package core

import (
	"fmt"
	"net/url"
	"strings"
)

const (
	BrowserWhitelist = "whitelist"
	BrowserBlacklist = "blacklist"
	BrowserOff       = "off"
)

type BrowserAccess struct {
	Mode      string   `json:"mode"`
	Whitelist []string `json:"whitelist"`
	Blacklist []string `json:"blacklist"`
}

func DefaultBrowserWhitelist() []string {
	return []string{
		"bilibili.com", "www.bilibili.com", "m.bilibili.com", "live.bilibili.com", "player.bilibili.com", "space.bilibili.com", "search.bilibili.com",
		"v.qq.com", "m.v.qq.com", "sports.qq.com",
		"iqiyi.com", "www.iqiyi.com", "m.iqiyi.com",
		"youku.com", "www.youku.com", "v.youku.com", "m.youku.com",
		"mgtv.com", "www.mgtv.com", "m.mgtv.com",
		"acfun.cn", "www.acfun.cn", "m.acfun.cn", "live.acfun.cn",
		"ixigua.com", "www.ixigua.com", "m.ixigua.com",
		"douyin.com", "www.douyin.com", "live.douyin.com",
		"kuaishou.com", "www.kuaishou.com", "live.kuaishou.com",
		"douyu.com", "www.douyu.com", "m.douyu.com", "live.douyu.com",
		"huya.com", "www.huya.com", "m.huya.com",
		"tv.cctv.com", "v.cctv.com", "yangshipin.cn", "www.yangshipin.cn",
		"miguvideo.com", "www.miguvideo.com", "m.miguvideo.com",
		"tv.sohu.com", "m.tv.sohu.com", "www.pptv.com", "v.pptv.com",
	}
}

func (a *BrowserAccess) normalize() {
	a.Mode = strings.ToLower(strings.TrimSpace(a.Mode))
	if a.Mode == "" {
		a.Mode = BrowserWhitelist
	}
	// Missing means upgrade from an older config. An explicit [] allows no sites.
	if a.Whitelist == nil {
		a.Whitelist = DefaultBrowserWhitelist()
	}
	if a.Blacklist == nil {
		a.Blacklist = []string{}
	}
}

func validBrowserHost(host string) bool {
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, ch := range label {
			if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-') {
				return false
			}
		}
	}
	return true
}

func (a BrowserAccess) validate() error {
	switch a.Mode {
	case BrowserWhitelist, BrowserBlacklist, BrowserOff:
	default:
		return fmt.Errorf("未知浏览器访问模式 %q", a.Mode)
	}
	for _, list := range [][]string{a.Whitelist, a.Blacklist} {
		for _, entry := range list {
			host := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(entry)), "*.")
			if !validBrowserHost(host) {
				return fmt.Errorf("无效的浏览器域名 %q，请填写域名或 *.example.com", entry)
			}
		}
	}
	return nil
}

// An immutable policy is shared by all rooms on one standalone server.
type browserPolicy struct {
	blacklist bool
	hosts     map[string]bool
}

func (a BrowserAccess) policy() *browserPolicy {
	if a.Mode == BrowserOff {
		return nil
	}
	p := &browserPolicy{blacklist: a.Mode == BrowserBlacklist, hosts: make(map[string]bool)}
	entries := a.Whitelist
	if p.blacklist {
		entries = a.Blacklist
	}
	for _, entry := range entries {
		p.hosts[strings.ToLower(strings.TrimSpace(entry))] = true
	}
	return p
}

func (p *browserPolicy) allows(u *url.URL) bool {
	if u.User != nil || strings.HasPrefix(u.Host, "[") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if !validBrowserHost(host) {
		return false
	}
	if !p.blacklist {
		port := u.Port()
		if port != "" && !(u.Scheme == "https" && port == "443" || u.Scheme == "http" && port == "80") {
			return false
		}
	}
	if p.hosts[host] {
		return !p.blacklist
	}
	for {
		_, suffix, ok := strings.Cut(host, ".")
		if !ok {
			return p.blacklist
		}
		if p.hosts["*."+suffix] || (p.blacklist && p.hosts[suffix]) {
			return !p.blacklist
		}
		host = suffix
	}
}
