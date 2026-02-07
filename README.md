# site-translator

将英文网站递归爬取并用 LLM 翻译为中文，生成可本地浏览的静态站点。

## 起因

RabbitMQ 官方文档 (https://www.rabbitmq.com/tutorials) 没有中文版，浏览器翻译插件每页都要点，AI 翻译插件质量也一般。想要一个工具：输入一个网址，输出一个翻译好的本地静态网站。

## 要做的事

### 1. 爬虫模块
- 输入：起始 URL（如 `https://www.rabbitmq.com/tutorials`）
- DFS 递归爬取同域名下的子页面
- 下载 HTML 页面，同时保存 CSS/JS/图片等静态资源
- 控制爬取深度和范围（避免爬到无关页面）
- 适当 rate limit，别把人家服务器打挂

### 2. 翻译模块
- 解析 HTML，提取文本节点（保留 HTML 结构和标签）
- 调用 LLM API 按段落翻译（我已提供 .env 文件，包含OPENAI_API_KEY、OPENAI_BASE_URL、OPENAI_MODEL）
- System prompt 中注明是技术文档，指定保留术语不翻译
- 翻译后写回 HTML 结构

### 3. 链接重写
- 将页面内的链接改为指向本地文件路径
- 保持目录结构与原站一致

### 4. 静态站点输出
- 输出到 `output/` 目录，记得上gitignore
- 自动挂载标准库文件服务器
- 保留原站的样式和布局

## 技术偏好

尽量减少依赖。当然如果有些库很方便，也可以用。
GO语言。


# 疑问

我没写过爬虫。我想知道爬虫爬网页是怎么知道哪些是子页面呢？

是简单的机器判断吗？还是需要更复杂的算法？怎么知道是不是相关页面？会不会深度太大，会不会爬到无关页面？

爬取页面判断相关性，可以不可以用 LLM 来做？

大概要消耗多少 token? 我用 deepseek 便宜一点，大概要多少钱？

我自己写过一个 agent 框架 github.com/eastLaugh/agent , 对这个有帮助吗？你可以调研一下。如果不使用的话，使用 openai-go 库会更好吗？或者更本质的，agent 有必要吗？open api 的原生 function tool 是不是更方便。

此外，如果过度依赖此工具，会不会导致英文水平下降？我不是很喜欢用功学英语，但也不希望变生疏。有没有兼顾的方法


## 使用方式（预期）

```bash
# 爬取并翻译，自动运行文件服务器
go run . https://www.rabbitmq.com/tutorials
```