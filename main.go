package main

import (
	"fmt"
	"net/http"
	"os"

	"github.com/joho/godotenv"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("用法: go run . <URL>")
		fmt.Println("示例: go run . https://www.rabbitmq.com/tutorials")
		os.Exit(1)
	}

	// 加载 .env
	godotenv.Load()

	startURL := os.Args[1]

	// 1. 爬取
	fmt.Println("=== 开始爬取 ===")
	htmlFiles, err := Crawl(startURL)
	if err != nil {
		fmt.Fprintf(os.Stderr, "爬取失败: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("=== 爬取完成，共 %d 个 HTML 页面 ===\n\n", len(htmlFiles))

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
	addr := "localhost:8080"
	fmt.Printf("启动服务器: http://%s\n", addr)
	fmt.Printf("服务目录: %s\n", dir)
	fmt.Println("按 Ctrl+C 退出")
	if err := http.ListenAndServe(addr, http.FileServer(http.Dir(dir))); err != nil {
		fmt.Fprintf(os.Stderr, "服务器错误: %v\n", err)
		os.Exit(1)
	}
}
