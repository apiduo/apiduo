package common

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
)

// apiduo 实例级门面（surface）。
//
// surface 只决定同一份代码/同一镜像对外的页面壳、可达路由、默认落地与支付回跳，
// 不是权限边界，也不进数据库：它是实例级只读环境配置（详见
// docs/apiduo/coding-plan-domain-surface-design.md）。
const (
	SurfaceFull   = "full"
	SurfaceCoding = "coding"

	ApiduoSurfaceEnv            = "APIDUO_SURFACE"
	ApiduoCodingHostsEnv        = "APIDUO_CODING_HOSTS"
	ApiduoCodingPublicOriginEnv = "APIDUO_CODING_PUBLIC_ORIGIN"
)

// ParseApiduoSurface 解析 APIDUO_SURFACE 的取值：缺省或 full 为全站门面，coding 为独立运营门面。
func ParseApiduoSurface(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", SurfaceFull:
		return SurfaceFull, nil
	case SurfaceCoding:
		return SurfaceCoding, nil
	default:
		return "", fmt.Errorf("invalid %s %q: must be %q or %q", ApiduoSurfaceEnv, raw, SurfaceFull, SurfaceCoding)
	}
}

// ApiduoSurfaceFromEnv 读取并校验 APIDUO_SURFACE。
func ApiduoSurfaceFromEnv() (string, error) {
	return ParseApiduoSurface(os.Getenv(ApiduoSurfaceEnv))
}

// ApiduoSurface 返回实例默认门面；非法值按 full 处理（启动时 InitApiduoSurface 会先失败）。
func ApiduoSurface() string {
	surface, err := ApiduoSurfaceFromEnv()
	if err != nil {
		return SurfaceFull
	}
	return surface
}

func normalizeApiduoSurfaceHost(raw string) string {
	host := strings.ToLower(strings.TrimSpace(raw))
	if host == "" {
		return ""
	}
	if splitHost, _, err := net.SplitHostPort(host); err == nil {
		host = splitHost
	}
	return strings.TrimSuffix(host, ".")
}

// ApiduoCodingHosts 解析 APIDUO_CODING_HOSTS（逗号分隔 host），供同实例双域名按 Host 命中 coding 门面。
func ApiduoCodingHosts() (map[string]struct{}, error) {
	raw := os.Getenv(ApiduoCodingHostsEnv)
	hosts := make(map[string]struct{})
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if strings.ContainsAny(item, "/?#@") {
			return nil, fmt.Errorf("invalid %s entry %q: expected host[:port]", ApiduoCodingHostsEnv, item)
		}
		host := normalizeApiduoSurfaceHost(item)
		if host == "" {
			return nil, fmt.Errorf("invalid %s entry %q: empty host", ApiduoCodingHostsEnv, item)
		}
		hosts[host] = struct{}{}
	}
	return hosts, nil
}

// ApiduoSurfaceForHost 返回请求 Host 对应的门面：命中 APIDUO_CODING_HOSTS 即 coding，否则回落到实例默认门面。
var siteSurfaceResolver func(string) string

func RegisterSiteSurfaceResolver(fn func(string) string) {
	siteSurfaceResolver = fn
}

func ApiduoSurfaceForHost(host string) string {
	normalized := normalizeApiduoSurfaceHost(host)
	if normalized != "" && siteSurfaceResolver != nil {
		if s := siteSurfaceResolver(normalized); s == SurfaceCoding || s == SurfaceFull {
			return s
		}
	}
	if normalized != "" {
		if hosts, err := ApiduoCodingHosts(); err == nil {
			if _, ok := hosts[normalized]; ok {
				return SurfaceCoding
			}
		}
	}
	return ApiduoSurface()
}

// ParseApiduoCodingPublicOrigin 校验 APIDUO_CODING_PUBLIC_ORIGIN：必须是 http(s) 绝对 origin（可带尾斜杠）。
func ParseApiduoCodingPublicOrigin(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid %s %q: %w", ApiduoCodingPublicOriginEnv, raw, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("invalid %s %q: scheme must be http or https", ApiduoCodingPublicOriginEnv, raw)
	}
	if parsed.Host == "" {
		return "", fmt.Errorf("invalid %s %q: host is required", ApiduoCodingPublicOriginEnv, raw)
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || strings.TrimRight(parsed.Path, "/") != "" {
		return "", fmt.Errorf("invalid %s %q: expected an origin without path, query or fragment", ApiduoCodingPublicOriginEnv, raw)
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

// ApiduoCodingPublicOrigin 返回规范化后的公开 origin；未配置或非法返回空串。
func ApiduoCodingPublicOrigin() string {
	origin, err := ParseApiduoCodingPublicOrigin(os.Getenv(ApiduoCodingPublicOriginEnv))
	if err != nil {
		return ""
	}
	return origin
}

// InitApiduoSurface 校验全部门面环境变量；非法值让进程在启动阶段失败，不静默回退。
func InitApiduoSurface() error {
	surface, err := ApiduoSurfaceFromEnv()
	if err != nil {
		return err
	}
	hosts, err := ApiduoCodingHosts()
	if err != nil {
		return err
	}
	origin, err := ParseApiduoCodingPublicOrigin(os.Getenv(ApiduoCodingPublicOriginEnv))
	if err != nil {
		return err
	}
	if len(hosts) > 0 && origin == "" {
		return fmt.Errorf("%s is required when %s is configured", ApiduoCodingPublicOriginEnv, ApiduoCodingHostsEnv)
	}
	if surface == SurfaceCoding || len(hosts) > 0 || origin != "" {
		SysLog(LogText("apiduo surface initialized: surface=%s coding_hosts=%d public_origin=%s", surface, len(hosts), origin))
	}
	return nil
}
