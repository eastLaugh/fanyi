package main

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("用法: go run . <URL> [描述]")
		fmt.Println("示例: go run . https://www.rabbitmq.com/tutorials \"Go语言的RabbitMQ教程\"")
		os.Exit(1)
	}

	startURL := os.Args[1]
	description := ""
	if len(os.Args) >= 3 {
		description = os.Args[2]
	}

	// 1. 爬取
	fmt.Println("=== 开始爬取 ===")
	htmlFiles, err := Crawl(startURL, description)
	if err != nil {
		fmt.Fprintf(os.Stderr, "爬取失败: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("=== 爬取完成，共 %d 个 HTML 页面 ===\n", len(htmlFiles))
	fmt.Print("\a") // 终端响铃
	fmt.Print("请检查 output/ 目录，按回车继续翻译...")
	bufio.NewReader(os.Stdin).ReadBytes('\n')

	// 2. 翻译
	fmt.Println("=== 开始翻译 ===")
	if err := TranslateAll(htmlFiles); err != nil {
		fmt.Fprintf(os.Stderr, "翻译失败: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("=== 翻译完成 ===")
	fmt.Println()

	// 3. 启动文件服务器
	dir := OutputDir(startURL)
	ln, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		fmt.Fprintf(os.Stderr, "服务器错误: %v\n", err)
		os.Exit(1)
	}
	u, _ := url.Parse(startURL)
	origin := u.Scheme + "://" + u.Host
	handler := fallbackHandler(dir, origin)
	fmt.Printf("启动服务器: http://%s%s\n", ln.Addr(), u.Path)
	fmt.Println("按 Ctrl+C 退出")
	panic(http.Serve(ln, handler))

}

// fallbackHandler 本地有文件就 serve，没有就 302 到原站
func fallbackHandler(dir, origin string) http.Handler {
	fs := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		localPath := filepath.Join(dir, filepath.FromSlash(r.URL.Path))
		if _, err := os.Stat(localPath); err == nil {
			fs.ServeHTTP(w, r)
			return
		}
		target := origin + r.URL.Path
		fmt.Fprintf(os.Stderr, "[redirect] %s → %s\n", r.URL.Path, target)
		http.Redirect(w, r, target, http.StatusFound)
	})
}
