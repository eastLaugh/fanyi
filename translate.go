package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"golang.org/x/net/html"
)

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

const systemPrompt = `你是技术文档翻译器。将用户提供的 HTML 片段从英文翻译为中文。
规则：
- 保留所有 HTML 标签不变（如 <em>, <strong>, <a href="...">, <code> 等）
- 只翻译标签之间的文本内容
- 保留专有名词（如 RabbitMQ, AMQP, Erlang, Go 等）不翻译
- 保留代码片段、命令、变量名不翻译
- 只输出翻译后的 HTML 片段，不要解释、不要添加额外内容
- 如果输入只含代码或专有名词，原样返回`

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

	for i, f := range files {
		fmt.Printf("[translate] (%d/%d) %s\n", i+1, len(files), f)
		if err := translateFile(client, model, f); err != nil {
			fmt.Printf("[translate] error %s: %v\n", f, err)
		}
	}
	return nil
}

func translateFile(client openai.Client, model string, filePath string) error {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return err
	}

	doc, err := html.Parse(strings.NewReader(string(data)))
	if err != nil {
		return err
	}

	// 递归查找块级元素并翻译其 innerHTML
	if err := translateNode(client, model, doc); err != nil {
		return err
	}

	// 写回文件
	f, err := os.Create(filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	return html.Render(f, doc)
}

// translateNode 递归遍历 DOM，找到块级元素就翻译其 innerHTML
func translateNode(client openai.Client, model string, n *html.Node) error {
	if n.Type == html.ElementNode && skipTags[n.Data] {
		return nil
	}

	if n.Type == html.ElementNode && blockTags[n.Data] {
		// 提取 innerHTML
		inner := innerHTML(n)
		if !needsTranslation(inner) {
			return nil
		}

		// 调 LLM 翻译
		translated, err := callLLM(client, model, inner)
		if err != nil {
			fmt.Printf("[translate] LLM error, skipping block: %v\n", err)
			return nil // 跳过这个块，继续翻译其他的
		}

		// 用翻译后的 HTML 替换子节点
		if err := replaceChildren(n, translated); err != nil {
			fmt.Printf("[translate] parse error, keeping original: %v\n", err)
		}
		return nil // 不再递归进入子节点
	}

	// 非块级元素，继续递归
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if err := translateNode(client, model, c); err != nil {
			return err
		}
	}
	return nil
}

// innerHTML 获取节点的 innerHTML（所有子节点序列化为 HTML 字符串）
func innerHTML(n *html.Node) string {
	var buf bytes.Buffer
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		html.Render(&buf, c)
	}
	return buf.String()
}

// replaceChildren 用新的 HTML 片段替换节点的所有子节点
func replaceChildren(n *html.Node, newHTML string) error {
	// 解析新 HTML 片段
	nodes, err := html.ParseFragment(strings.NewReader(newHTML), n)
	if err != nil {
		return err
	}

	// 删除旧子节点
	for n.FirstChild != nil {
		n.RemoveChild(n.FirstChild)
	}

	// 添加新子节点
	for _, child := range nodes {
		n.AppendChild(child)
	}
	return nil
}

// needsTranslation 判断 HTML 片段是否包含需要翻译的英文文本
func needsTranslation(s string) bool {
	// 去掉所有 HTML 标签后检查是否有英文字母
	inTag := false
	hasAlpha := false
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
			hasAlpha = true
			break
		}
	}
	return hasAlpha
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

	return resp.Choices[0].Message.Content, nil
}
