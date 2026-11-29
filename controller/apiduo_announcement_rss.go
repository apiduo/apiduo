package controller

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/gin-gonic/gin"
)

// 公告的 RSS 输出。匿名可读 —— 与登录页同一条边界：公网上说得出口的才出去，
// 由 console_setting.GetPublicFeed 决定哪些算，这里只负责格式。
//
// 用 encoding/xml 而不是拼字符串：公告正文允许 Markdown/HTML，手拼一定会
// 在某条公告上产生非法 XML，而且是订阅者那边解析失败，服务器这边毫无感觉。

type rssGUID struct {
	IsPermaLink bool   `xml:"isPermaLink,attr"`
	Value       string `xml:",chardata"`
}

type rssItem struct {
	Title       string  `xml:"title"`
	Link        string  `xml:"link"`
	GUID        rssGUID `xml:"guid"`
	PubDate     string  `xml:"pubDate"`
	Description string  `xml:"description"`
	Category    string  `xml:"category,omitempty"`
}

type rssChannel struct {
	Title         string    `xml:"title"`
	Link          string    `xml:"link"`
	Description   string    `xml:"description"`
	Language      string    `xml:"language"`
	LastBuildDate string    `xml:"lastBuildDate"`
	Items         []rssItem `xml:"item"`
}

type rssFeed struct {
	XMLName xml.Name   `xml:"rss"`
	Version string     `xml:"version,attr"`
	Channel rssChannel `xml:"channel"`
}

// siteBaseURL 是 RSS 里 <link> 需要的绝对地址。
//
// 优先用配置的站点地址：反向代理后面 c.Request.Host 是内网名，订阅者点不开。
// 配置还是默认值时退回请求头推导，至少在本机调试时是对的。
func siteBaseURL(c *gin.Context) string {
	addr := strings.TrimRight(system_setting.ServerAddress, "/")
	if addr != "" && !strings.Contains(addr, "localhost") {
		return addr
	}
	scheme := "http"
	if c.Request.TLS != nil || c.GetHeader("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + c.Request.Host
}

func rssText(item map[string]any, key string) string {
	value, _ := item[key].(string)
	return strings.TrimSpace(value)
}

// rssID 把 id 转成字符串。JSON 解析后的数字是 float64，直接取 string 会拿到
// 空串，guid 就退化成 announcement--<时间>，两条同秒的公告会撞。
func rssID(item map[string]any) string {
	id, exists := item["id"]
	if !exists || id == nil {
		return ""
	}
	return fmt.Sprint(id)
}

// rssSummary 是纯文本摘要：标题为空时拿它顶，正文里换行压成一行。
func rssSummary(content string, limit int) string {
	flat := strings.Join(strings.Fields(content), " ")
	runes := []rune(flat)
	if len(runes) <= limit {
		return flat
	}
	return string(runes[:limit]) + "…"
}

// buildAnnouncementFeed 只负责把公告转成 feed 结构，不做 IO。
//
// 抽出来是为了能被测试直接调用：RSS 是机器读的格式，一条公告里的裸 < 就能让
// 所有订阅者解析失败，而服务器这边毫无感觉。
func buildAnnouncementFeed(base string, items []map[string]any) rssFeed {
	feed := rssFeed{
		Version: "2.0",
		Channel: rssChannel{
			Title:         common.SystemName + " · Announcements",
			Link:          base + "/announcements",
			Description:   "Platform announcements and feature updates",
			Language:      "zh-cn",
			LastBuildDate: time.Now().Format(time.RFC1123Z),
		},
	}

	for _, item := range items {
		content := rssText(item, "content")
		title := rssText(item, "title")
		if title == "" {
			title = rssSummary(content, 60)
		}
		published, err := time.Parse(time.RFC3339, rssText(item, "publishDate"))
		if err != nil {
			// 时间解析不了的条目跳过而不是猜一个时间：RSS 阅读器按 pubDate 排序，
			// 猜一个会让它在时间线上错位
			continue
		}
		// guid 要能区分「同 id 但改过内容」的两次下发。优先用 updatedAt：
		// 正文被改过之后，订阅者那边应该重新看到这条，而不是因为 id 相同被
		// 阅读器当成已读。没有 updatedAt 的存量公告退回 publishDate。
		version := rssText(item, "updatedAt")
		if version == "" {
			version = published.Format(time.RFC3339)
		}
		guid := "announcement-" + rssID(item) + "-" + version
		feed.Channel.Items = append(feed.Channel.Items, rssItem{
			Title:       title,
			Link:        base + "/announcements",
			GUID:        rssGUID{IsPermaLink: false, Value: guid},
			PubDate:     published.Format(time.RFC1123Z),
			Description: content,
			Category:    rssText(item, "type"),
		})
	}

	return feed
}

// ListAnnouncementRSS 输出公告的 RSS 2.0 订阅源。
func ListAnnouncementRSS(c *gin.Context) {
	feed := buildAnnouncementFeed(siteBaseURL(c), console_setting.GetPublicFeed(50))

	body, err := xml.MarshalIndent(feed, "", "  ")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "failed to render feed"})
		return
	}

	// 五分钟缓存：订阅者多是轮询，没必要每次回源
	c.Header("Cache-Control", "public, max-age=300")
	c.Data(http.StatusOK, "application/rss+xml; charset=utf-8", append([]byte(xml.Header), body...))
}
