package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"golang.org/x/net/html"
)

const translateWorkers = 50

// 跳过整个子树不翻译的标签
var skipTags = map[string]bool{
	"script":   true,
	"style":    true,
	"pre":      true,
	"code":     true,
	"noscript": true,
	"svg":      true,
	"math":     true,
}

// 块级元素：这些元素的 innerHTML 作为一个整体发给 LLM 翻译
var blockTags = map[string]bool{
	"p": true, "li": true, "td": true, "th": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"blockquote": true, "figcaption": true, "dt": true, "dd": true,
	"summary": true, "caption": true, "label": true,
}

var totalPromptTokens atomic.Int64
var totalCompletionTokens atomic.Int64

var systemPrompt = `你是技术文档翻译器。将用户提供的 HTML 片段从英文翻译为中文，或参见最下方用户提供的翻译需求。
规则：
- 保留所有 HTML 标签不变（如 <em>, <strong>, <a href="...">, <code> 等）
- 只翻译标签之间的文本内容
- 保留专有名词不翻译
- 保留代码片段、命令、变量名不翻译
- 只输出翻译后的 HTML 片段，不要解释、不要添加额外内容
- 如果输入只含代码或专有名词，原样返回
- 对于一些常用词汇，如 Queue Exchange Topic Broker 等概念，谨慎翻译
- 由于语言的固有特性，如果直译较难理解，或会造成长难句，请尝试意译
- 特殊语境下，可以保持原文
- 关键名词、概念可适当用括号注明原文

用户提供的翻译需求：
`

// translateBlock 表示一个待翻译的块级元素
type translateBlock struct {
	node  *html.Node
	inner string
}

// fileBlocks 表示一个文件及其中需要翻译的块
type fileBlocks struct {
	filePath string
	doc      *html.Node
	blocks   []translateBlock
}

// TranslateAll 翻译所有 HTML 文件
func TranslateAll(files []string) error {
	apiKey := os.Getenv("OPENAI_API_KEY")
	baseURL := os.Getenv("OPENAI_BASE_URL")
	model := os.Getenv("OPENAI_MODEL")

	if apiKey == "" || model == "" {
		return fmt.Errorf("missing OPENAI_API_KEY or OPENAI_MODEL in .env")
	}

	opts := []option.RequestOption{
		option.WithAPIKey(apiKey),
	}
	if baseURL != "" {
		opts = append(opts, option.WithBaseURL(baseURL))
	}
	client := openai.NewClient(opts...)

	// 1. 解析所有文件，收集所有块
	var allFiles []fileBlocks
	var allBlocks []*translateBlock // 指向所有块的指针，用于全局并发

	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			fmt.Printf("[translate] read error %s: %v\n", f, err)
			continue
		}
		doc, err := html.Parse(strings.NewReader(string(data)))
		if err != nil {
			fmt.Printf("[translate] parse error %s: %v\n", f, err)
			continue
		}
		var blocks []translateBlock
		collectBlocks(doc, &blocks)

		fb := fileBlocks{filePath: f, doc: doc, blocks: blocks}
		allFiles = append(allFiles, fb)

		for i := range fb.blocks {
			allBlocks = append(allBlocks, &allFiles[len(allFiles)-1].blocks[i])
		}
	}

	fmt.Printf("[translate] 共 %d 个文件，%d 个文本块，%d 个 worker\n", len(allFiles), len(allBlocks), translateWorkers)

	// 2. 全局并发翻译所有块
	tasks := make(chan int, len(allBlocks))
	for i := range allBlocks {
		tasks <- i
	}
	close(tasks)

	var wg sync.WaitGroup
	for range translateWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range tasks {
				translated, err := callLLM(client, model, allBlocks[i].inner)
				if err != nil {
					fmt.Printf("[translate] LLM error, skipping block: %v\n", err)
					continue
				}
				allBlocks[i].inner = translated
			}
		}()
	}
	wg.Wait()

	// 3. 写回所有文件
	for _, fb := range allFiles {
		for _, b := range fb.blocks {
			if err := replaceChildren(b.node, b.inner); err != nil {
				fmt.Printf("[translate] parse error, keeping original: %v\n", err)
			}
		}
		f, err := os.Create(fb.filePath)
		if err != nil {
			fmt.Printf("[translate] write error %s: %v\n", fb.filePath, err)
			continue
		}
		html.Render(f, fb.doc)
		f.Close()
	}

	prompt := totalPromptTokens.Load()
	completion := totalCompletionTokens.Load()
	// DeepSeek 参考价格：输入 2元/百万tokens，输出 3元/百万tokens
	cost := float64(prompt)*2.0/1_000_000 + float64(completion)*3.0/1_000_000
	fmt.Printf("[translate] 总计消耗 %d tokens（输入 %d + 输出 %d），参考价格 ¥%.2f\n", prompt+completion, prompt, completion, cost)
	return nil
}

// collectBlocks 递归收集所有需要翻译的块级元素
func collectBlocks(n *html.Node, blocks *[]translateBlock) {
	if n.Type == html.ElementNode && skipTags[n.Data] {
		return
	}

	if n.Type == html.ElementNode && blockTags[n.Data] {
		inner := innerHTML(n)
		if needsTranslation(inner) {
			*blocks = append(*blocks, translateBlock{node: n, inner: inner})
		}
		return
	}

	for c := n.FirstChild; c != nil; c = c.NextSibling {
		collectBlocks(c, blocks)
	}
}

// innerHTML 获取节点的 innerHTML
func innerHTML(n *html.Node) string {
	var buf bytes.Buffer
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		html.Render(&buf, c)
	}
	return buf.String()
}

// replaceChildren 用新的 HTML 片段替换节点的所有子节点
func replaceChildren(n *html.Node, newHTML string) error {
	nodes, err := html.ParseFragment(strings.NewReader(newHTML), n)
	if err != nil {
		return err
	}

	for n.FirstChild != nil {
		n.RemoveChild(n.FirstChild)
	}

	for _, child := range nodes {
		n.AppendChild(child)
	}
	return nil
}

// needsTranslation 判断 HTML 片段是否包含需要翻译的英文文本
func needsTranslation(s string) bool {
	inTag := false
	for _, r := range s {
		if r == '<' {
			inTag = true
			continue
		}
		if r == '>' {
			inTag = false
			continue
		}
		if !inTag && ((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')) {
			return true
		}
	}
	return false
}

func callLLM(client openai.Client, model string, text string) (string, error) {
	ctx := context.Background()

	resp, err := client.Chat.Completions.New(ctx, openai.ChatCompletionNewParams{
		Model: model,
		Messages: []openai.ChatCompletionMessageParamUnion{
			openai.SystemMessage(systemPrompt),
			openai.UserMessage(text),
		},
	})
	if err != nil {
		return "", fmt.Errorf("LLM API error: %w", err)
	}

	if len(resp.Choices) == 0 {
		return "", fmt.Errorf("LLM returned no choices")
	}

	totalPromptTokens.Add(resp.Usage.PromptTokens)
	totalCompletionTokens.Add(resp.Usage.CompletionTokens)

	return resp.Choices[0].Message.Content, nil
}
