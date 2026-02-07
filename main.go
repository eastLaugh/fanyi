package main

import (
	"cmp"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/joho/godotenv"
)

var server bool

func init() {
	flag.BoolVar(&server, "server", false, "启动文件服务器")

	err := godotenv.Load()
	if err != nil {
		panic(err)
	}

	systemPrompt = systemPrompt + cmp.Or(os.Getenv("FANYI_SYSTEM_PROMPT"), os.Getenv("SYSTEM_PROMPT"), "(用户未提供提示词)")
	fmt.Printf("\033[90m%s\033[0m\n", systemPrompt)
}

func main() {
	flag.Parse()

	if server || len(flag.Args()) == 0 {
		serve()
		return
	}

	if len(flag.Args()) < 1 {
		fmt.Println(`用法: fanyi <URL> [描述]
示例: fanyi https://www.rabbitmq.com/tutorials "Go语言的RabbitMQ教程"

不传入 args 时，启动过往翻译过的文件服务器
示例: fanyi
		`)
		return
	}

	startURL := flag.Arg(0)
	description := ""
	if len(flag.Args()) >= 2 {
		description = flag.Arg(1)
	}

	// 1. 爬取
	fmt.Println("=== 开始爬取 ===")
	htmlFiles, err := Crawl(startURL, description)
	if err != nil {
		panic(err)
	}
	fmt.Printf("=== 爬取完成，共 %d 个 HTML 页面 ===\n", len(htmlFiles))
	fmt.Print("\a") // 响铃
	fmt.Print("请检查 output/ 目录，按回车继续翻译...")
	fmt.Scan()

	// 2. 翻译
	fmt.Println("=== 开始翻译 ===")
	if err := TranslateAll(htmlFiles); err != nil {
		panic(err)
	}
	fmt.Println("=== 翻译完成 ===")
	fmt.Println()

	// 3. 启动文件服务器
	u, err := url.Parse(startURL)
	if err != nil {
		panic(err)
	}

	// origin := u.Scheme + "://" + u.Host
	// handler := fallbackHandler(dir, origin)
	// _ = handler
	port := run(u.Host)
	u.Host = fmt.Sprintf("localhost:%d", port)
	fmt.Printf("%-20s  监听于 http://localhost:%d%s\n", u.Host, port, u.Path)

	select {}

}

func serve() {
	files, err := os.ReadDir("output")
	if err != nil {
		panic(err)
	}

	for _, entry := range files {
		if !entry.IsDir() {
			continue
		}

		port := run(entry.Name())
		fmt.Printf("%-20s  监听于 http://localhost:%d\n", entry.Name(), port)

	}

	select {}
}

func run(folder string) (port int) {

	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		panic(err)
	}

	go http.Serve(ln,
		fallback404(
			http.FileServer(
				http.Dir(filepath.Join("output", folder)),
			),
			folder,
		),
	)

	return ln.Addr().(*net.TCPAddr).Port
}

func isHTMLPath(path string) bool {
	return strings.HasSuffix(path, ".html") || path == "" || path == "/" || strings.HasSuffix(path, "/")
}

func fallback404(next http.Handler, folder string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		target := "http://" + folder + path
		var is404 bool

		if isHTMLPath(path) {
			w = &interceptResponseWriter{w, &is404}
		}
		next.ServeHTTP(w, r)

		if is404 {
			w.WriteHeader(http.StatusOK)
			fmt.Fprintf(w, "未下载 %s 可以考虑访问 %s\n", path, target)
			fmt.Fprintf(os.Stderr, "未下载 %s 可以考虑访问 %s\n", path, target)
		}
	})
}

type interceptResponseWriter struct {
	http.ResponseWriter
	is404 *bool
}

func (w *interceptResponseWriter) WriteHeader(status int) {
	if status == http.StatusNotFound {
		*w.is404 = true
		return
	}

	*w.is404 = false
	w.ResponseWriter.WriteHeader(status)
}

func (w *interceptResponseWriter) Write(p []byte) (n int, err error) {
	if *w.is404 {
		return len(p), nil // 假装写入成功
	}
	return w.ResponseWriter.Write(p)
}
