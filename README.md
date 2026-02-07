# fanyi

输入一个网址，爬取同前缀下的页面和静态资源，用 LLM 翻译成中文，输出可本地浏览的静态站点。

## 用法

```bash
# 环境变量自己设（如 export 或 set -a && source .env）
export OPENAI_API_KEY=sk-xxx
export OPENAI_BASE_URL=https://api.deepseek.com
export OPENAI_MODEL=deepseek-chat

# 爬取并翻译
go run . https://www.rabbitmq.com/tutorials

# 可选：加描述，用 LLM 过滤链接（只爬相关的）
go run . https://go.dev/blog/ "首页所有文章"
go run . https://www.rabbitmq.com/tutorials "Go 语言的 RabbitMQ 教程"
```

流程：爬取 → 响铃并等回车（可先检查 output/）→ 翻译 → 启动文件服务器。访问本地没有的文件会 302 到原站，并在 stderr 打 `[redirect]`。

## 输出

- `output/<host>/` 下按原站路径保存 HTML 和静态资源
- 翻译阶段会打 token 消耗和参考价格（按 DeepSeek 单价算）
- 有描述时，爬虫的 LLM 过滤对话会写入 `llm.log`

## 依赖

- Go 1.21+
- `github.com/openai/openai-go/v3`
- `golang.org/x/net/html`

程序不读 .env。请手动设置环境变量。
