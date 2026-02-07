package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"golang.org/x/net/html"
)

const crawlWorkers = 50

// crawlResult 是 worker 返回给主循环的结果
type crawlResult struct {
	rawURL string
	body   []byte
	isHTML bool
	err    error
}

// crawlTask 是带深度和路径信息的爬取任务
type crawlTask struct {
	url   string
	depth int
	trail []string // 从起始页到当前页的路径链
}

// Crawl 从 startURL 开始并发爬取同前缀下的所有页面和静态资源。
// description 用于 LLM 语义过滤，为空则不过滤。
// 返回下载的 HTML 文件本地路径列表。
var llmLog *log.Logger

func initLLMLog() {
	f, err := os.OpenFile("llm.log", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		llmLog = log.New(os.Stderr, "[llm] ", 0)
		return
	}
	llmLog = log.New(f, "", log.LstdFlags)
}

func Crawl(startURL, description string) ([]string, error) {
	initLLMLog()

	base, err := url.Parse(startURL)
	if err != nil {
		return nil, fmt.Errorf("invalid URL: %w", err)
	}

	prefix := base.Path
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}

	visited := map[string]bool{}
	visited[startURL] = true

	var htmlFiles []string
	client := &http.Client{Timeout: 30 * time.Second}

	// 第一批任务
	pending := []crawlTask{{url: startURL, depth: 0, trail: []string{startURL}}}

	for len(pending) > 0 {
		// 取出当前批次（最多 crawlWorkers 个）
		batch := pending
		if len(batch) > crawlWorkers {
			batch = pending[:crawlWorkers]
		}
		pending = pending[len(batch):]

		// 并发爬取这一批
		results := make([]crawlResult, len(batch))
		var wg sync.WaitGroup
		for i, task := range batch {
			wg.Add(1)
			go func(i int, rawURL string) {
				defer wg.Done()
				results[i] = fetchURL(client, rawURL)
			}(i, task.url)
		}
		wg.Wait()

		// 处理结果：保存文件、提取新链接
		for i, res := range results {
			if res.err != nil {
				fmt.Printf("[crawl] skip %s: %v\n", batch[i].url, res.err)
				continue
			}

			u, _ := url.Parse(batch[i].url)
			depth := batch[i].depth
			trail := batch[i].trail
			localPath := urlToLocalPath(u)
			fmt.Printf("[crawl] %s\n", batch[i].url)

			if err := saveFile(localPath, res.body); err != nil {
				fmt.Printf("[crawl] save error %s: %v\n", localPath, err)
				continue
			}

			if !res.isHTML {
				continue
			}

			htmlFiles = append(htmlFiles, localPath)

			doc, err := html.Parse(strings.NewReader(string(res.body)))
			if err != nil {
				continue
			}

			// 提取子页面链接
			var candidates []string
			for _, link := range extractLinks(doc, u) {
				linkURL, err := url.Parse(link)
				if err != nil {
					continue
				}
				if linkURL.Host != base.Host {
					continue
				}
				normalized := linkURL.Scheme + "://" + linkURL.Host + linkURL.Path
				if visited[normalized] {
					continue
				}
				if strings.HasPrefix(linkURL.Path, prefix) || linkURL.Path == base.Path {
					candidates = append(candidates, normalized)
				}
			}

			// LLM 语义过滤
			if description != "" && len(candidates) > 0 {
				filtered, err := filterLinks(candidates, description, trail, depth, len(htmlFiles))
				if err != nil {
					fmt.Printf("[crawl] filter error, keeping all: %v\n", err)
					filtered = candidates
				}
				candidates = filtered
			}

			for _, c := range candidates {
				if !visited[c] {
					visited[c] = true
					pending = append(pending, crawlTask{url: c, depth: depth + 1, trail: append(append([]string{}, trail...), c)})
				}
			}

			// 提取静态资源
			for _, asset := range extractAssets(doc, u) {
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
				pending = append(pending, crawlTask{url: normalized, depth: depth + 1})
			}
		}
	}

	// 重写所有 HTML 文件中的链接
	for _, f := range htmlFiles {
		if err := rewriteLinks(f, base); err != nil {
			fmt.Printf("[crawl] rewrite error %s: %v\n", f, err)
		}
	}

	return htmlFiles, nil
}

func fetchURL(client *http.Client, rawURL string) crawlResult {
	resp, err := client.Get(rawURL)
	if err != nil {
		return crawlResult{rawURL: rawURL, err: err}
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return crawlResult{rawURL: rawURL, err: err}
	}
	ct := resp.Header.Get("Content-Type")
	return crawlResult{
		rawURL: rawURL,
		body:   body,
		isHTML: strings.Contains(ct, "text/html"),
	}
}

// urlToLocalPath 将 URL 映射为 output/ 下的本地文件路径
func urlToLocalPath(u *url.URL) string {
	p := u.Path
	if p == "" || strings.HasSuffix(p, "/") {
		p += "index.html"
	}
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

// OutputDir 返回某个 URL 对应的输出根目录
func OutputDir(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "output"
	}
	return filepath.Join("output", u.Host)
}

// pathPrefix 提取 URL 路径前缀
func pathPrefix(p string) string {
	if strings.HasSuffix(p, "/") {
		return p
	}
	return path.Dir(p) + "/"
}

// filterLinks 用 LLM 从候选链接中筛选与用户描述相关的链接
func filterLinks(candidates []string, description string, trail []string, depth, crawledCount int) ([]string, error) {
	apiKey := os.Getenv("OPENAI_API_KEY")
	baseURL := os.Getenv("OPENAI_BASE_URL")
	model := os.Getenv("OPENAI_MODEL")

	if apiKey == "" || model == "" {
		return candidates, nil
	}

	opts := []option.RequestOption{option.WithAPIKey(apiKey)}
	if baseURL != "" {
		opts = append(opts, option.WithBaseURL(baseURL))
	}
	client := openai.NewClient(opts...)

	// 构造编号列表
	var sb strings.Builder
	for i, c := range candidates {
		fmt.Fprintf(&sb, "%d. %s\n", i+1, c)
	}

	prompt := fmt.Sprintf(`用户想翻译的内容：%s

当前状态：
- 访问路径：%s
- BFS 深度：%d（0=起始页）
- 已爬取 HTML 页面数：%d

以下是从当前页面发现的新链接：
%s
请返回与用户目标**直接相关**的链接编号（逗号分隔，只返回数字，如 1,3,5）。
如果全部相关就返回 all。如果都不相关就返回 none。`, description, strings.Join(trail, " → "), depth, crawledCount, sb.String())

	sysMsg := `你是一个网站爬虫的链接过滤器。你的任务是判断哪些链接值得继续爬取。

核心原则：用户给出的描述界定了爬取范围。只爬用户想要的内容，不要自作主张扩大范围。

判断依据（按优先级）：
1. 访问路径：路径越长说明离起点越远。depth 0 是用户指定的起始页，从这里发现的链接最可能是用户想要的。depth >= 1 时，子页面中引用的其他页面通常不属于用户想要的范围，应返回 none，除非用户描述明确暗示需要深层内容。
2. 链接与用户描述的相关性：链接是否被用户描述直接覆盖？还是只是"沾边"？只选直接覆盖的。
3. 已爬取数量：已爬取页面越多，越应该收敛。超过 20 页时，只有非常明确相关的才选。
4. 避免归档/索引页：类似 /all、/archive、/tags、/page/2 这种会导致爆炸式展开的链接，除非用户明确要求，否则不选。

典型案例：
用户描述"首页所有文章"，起始页是一个博客首页，首页列了10篇文章。
- depth 0（首页）：选中10篇文章链接 → 正确
- depth 1（某篇文章页面）：文章里引用了其他3篇文章 → 应返回 none，因为那3篇不是"首页列出的文章"，是文章内部的引用，超出了用户描述的范围

输出格式：只输出编号（逗号分隔，如 1,3,5）。全部相关返回 all，都不相关返回 none。不要解释。`

	llmLog.Printf("=== filterLinks ===\n[system]\n%s\n[user]\n%s\n", sysMsg, prompt)

	resp, err := client.Chat.Completions.New(context.Background(), openai.ChatCompletionNewParams{
		Model: model,
		Messages: []openai.ChatCompletionMessageParamUnion{
			openai.SystemMessage(sysMsg),
			openai.UserMessage(prompt),
		},
	})
	if err != nil {
		llmLog.Printf("[error] %v\n", err)
		return candidates, fmt.Errorf("filter LLM error: %w", err)
	}

	if len(resp.Choices) == 0 {
		llmLog.Printf("[response] (no choices)\n")
		return candidates, nil
	}

	answer := strings.TrimSpace(resp.Choices[0].Message.Content)
	llmLog.Printf("[response] %s\n", answer)

	if strings.EqualFold(answer, "all") {
		return candidates, nil
	}
	if strings.EqualFold(answer, "none") {
		return nil, nil
	}

	// 解析编号
	var filtered []string
	for _, part := range strings.Split(answer, ",") {
		part = strings.TrimSpace(part)
		idx, err := strconv.Atoi(part)
		if err != nil || idx < 1 || idx > len(candidates) {
			continue
		}
		filtered = append(filtered, candidates[idx-1])
	}

	if len(filtered) == 0 {
		return candidates, nil // 解析失败就保留全部
	}

	fmt.Printf("[crawl] 过滤后保留 %d/%d 个链接\n", len(filtered), len(candidates))
	return filtered, nil
}
