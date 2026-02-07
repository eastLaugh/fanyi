package main

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// Crawl 从 startURL 开始 BFS 爬取同前缀下的所有页面和静态资源。
// 返回下载的 HTML 文件本地路径列表。
func Crawl(startURL string) ([]string, error) {
	base, err := url.Parse(startURL)
	if err != nil {
		return nil, fmt.Errorf("invalid URL: %w", err)
	}

	// 确保前缀以 / 结尾，方便匹配
	prefix := base.Path
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}

	visited := map[string]bool{}
	queue := []string{startURL}
	visited[startURL] = true

	var htmlFiles []string

	client := &http.Client{Timeout: 30 * time.Second}

	for len(queue) > 0 {
		rawURL := queue[0]
		queue = queue[1:]

		fmt.Printf("[crawl] %s\n", rawURL)

		resp, err := client.Get(rawURL)
		if err != nil {
			fmt.Printf("[crawl] skip %s: %v\n", rawURL, err)
			continue
		}

		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			fmt.Printf("[crawl] read error %s: %v\n", rawURL, err)
			continue
		}

		u, _ := url.Parse(rawURL)
		localPath := urlToLocalPath(u)

		// 保存文件
		if err := saveFile(localPath, body); err != nil {
			fmt.Printf("[crawl] save error %s: %v\n", localPath, err)
			continue
		}

		// 只对 HTML 页面解析链接
		ct := resp.Header.Get("Content-Type")
		if !strings.Contains(ct, "text/html") {
			continue
		}

		htmlFiles = append(htmlFiles, localPath)

		// 解析 HTML，提取链接和静态资源
		doc, err := html.Parse(strings.NewReader(string(body)))
		if err != nil {
			continue
		}

		links := extractLinks(doc, u)
		for _, link := range links {
			linkURL, err := url.Parse(link)
			if err != nil {
				continue
			}

			// 只处理同域名的链接
			if linkURL.Host != base.Host {
				continue
			}

			normalized := linkURL.Scheme + "://" + linkURL.Host + linkURL.Path
			if visited[normalized] {
				continue
			}
			visited[normalized] = true

			// 同前缀的 HTML 页面加入爬取队列
			if strings.HasPrefix(linkURL.Path, prefix) || linkURL.Path == base.Path {
				queue = append(queue, normalized)
			}
		}

		// 下载静态资源（CSS/JS/图片等）
		assets := extractAssets(doc, u)
		for _, asset := range assets {
			assetURL, err := url.Parse(asset)
			if err != nil {
				continue
			}
			if assetURL.Host != base.Host {
				continue
			}
			normalized := assetURL.Scheme + "://" + assetURL.Host + assetURL.Path
			if visited[normalized] {
				continue
			}
			visited[normalized] = true
			queue = append(queue, normalized)
		}

		// rate limit
		time.Sleep(500 * time.Millisecond)
	}

	// 重写所有 HTML 文件中的链接
	for _, f := range htmlFiles {
		if err := rewriteLinks(f, base); err != nil {
			fmt.Printf("[crawl] rewrite error %s: %v\n", f, err)
		}
	}

	return htmlFiles, nil
}

// urlToLocalPath 将 URL 映射为 output/ 下的本地文件路径
func urlToLocalPath(u *url.URL) string {
	p := u.Path
	if p == "" || strings.HasSuffix(p, "/") {
		p += "index.html"
	}
	// 如果路径没有扩展名，当作 HTML 页面
	if filepath.Ext(p) == "" {
		p += ".html"
	}
	return filepath.Join("output", u.Host, filepath.FromSlash(p))
}

func saveFile(localPath string, data []byte) error {
	dir := filepath.Dir(localPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(localPath, data, 0o644)
}

// extractLinks 提取页面中所有 <a href> 链接，返回绝对 URL
func extractLinks(doc *html.Node, base *url.URL) []string {
	var links []string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "a" {
			for _, attr := range n.Attr {
				if attr.Key == "href" {
					resolved := resolveURL(base, attr.Val)
					if resolved != "" {
						links = append(links, resolved)
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return links
}

// extractAssets 提取静态资源链接（CSS/JS/图片）
func extractAssets(doc *html.Node, base *url.URL) []string {
	var assets []string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			var attrName string
			switch n.Data {
			case "link":
				attrName = "href"
			case "script", "img":
				attrName = "src"
			}
			if attrName != "" {
				for _, attr := range n.Attr {
					if attr.Key == attrName {
						resolved := resolveURL(base, attr.Val)
						if resolved != "" {
							assets = append(assets, resolved)
						}
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return assets
}

func resolveURL(base *url.URL, ref string) string {
	if strings.HasPrefix(ref, "#") || strings.HasPrefix(ref, "mailto:") || strings.HasPrefix(ref, "javascript:") {
		return ""
	}
	r, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	resolved := base.ResolveReference(r)
	resolved.Fragment = ""
	resolved.RawQuery = ""
	return resolved.String()
}

// rewriteLinks 重写 HTML 文件中的链接为本地相对路径
func rewriteLinks(filePath string, base *url.URL) error {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return err
	}

	doc, err := html.Parse(strings.NewReader(string(data)))
	if err != nil {
		return err
	}

	var rewrite func(*html.Node)
	rewrite = func(n *html.Node) {
		if n.Type == html.ElementNode {
			// 需要重写 href 和 src 属性
			for i, attr := range n.Attr {
				if attr.Key != "href" && attr.Key != "src" {
					continue
				}
				linkURL, err := url.Parse(attr.Val)
				if err != nil {
					continue
				}
				resolved := base.ResolveReference(linkURL)
				if resolved.Host != base.Host {
					continue
				}

				// 计算本地相对路径
				targetLocal := urlToLocalPath(resolved)
				rel, err := filepath.Rel(filepath.Dir(filePath), targetLocal)
				if err != nil {
					continue
				}
				n.Attr[i].Val = filepath.ToSlash(rel)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			rewrite(c)
		}
	}
	rewrite(doc)

	f, err := os.Create(filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	return html.Render(f, doc)
}

// localPathForURL 返回给定 URL 对应的本地路径（供外部模块使用）
func localPathForURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return urlToLocalPath(u)
}

// OutputDir 返回某个 URL 对应的输出根目录
func OutputDir(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "output"
	}
	return filepath.Join("output", u.Host)
}

// pathPrefix 提取 URL 路径前缀（去掉最后一个 / 之后的部分）
func pathPrefix(p string) string {
	if strings.HasSuffix(p, "/") {
		return p
	}
	return path.Dir(p) + "/"
}
