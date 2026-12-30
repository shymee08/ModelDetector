package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"

	modeldetector "modeldetector"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "build-bank":
			buildBank(os.Args[2:])
			return
		case "rebuild-bank":
			rebuildBank(os.Args[2:])
			return
		case "evaluate-astra":
			evaluateAstra(os.Args[2:])
			return
		case "static":
			serveStatic(os.Args[2:])
			return
		case "probe":
			serve(os.Args[2:], true)
			return
		}
	}
	serve(os.Args[1:], false)
}

func serve(arguments []string, localProbe bool) {
	flags := flag.NewFlagSet("modeldetector", flag.ExitOnError)
	address := flags.String("addr", "127.0.0.1:7860", "HTTP 监听地址")
	root := flags.String("root", ".", "ModelDetector 项目目录")
	_ = flags.Parse(arguments)
	server, err := modeldetector.NewServer(*root)
	if err != nil {
		fatal(err)
	}
	var handler http.Handler = server.Handler()
	if localProbe {
		probeServer, err := modeldetector.NewLocalProbeServer(*root, server)
		if err != nil {
			fatal(err)
		}
		handler = probeServer.Handler()
	}
	fmt.Printf("ModelDetector 已启动：http://%s\n", *address)
	if localProbe {
		fmt.Println("本地 Codex / ZCode 身份探测模式")
	}
	if err := http.ListenAndServe(*address, handler); err != nil {
		fatal(err)
	}
}

func buildBank(arguments []string) {
	flags := flag.NewFlagSet("modeldetector build-bank", flag.ExitOnError)
	responses := flags.String("responses", "", "参考回答 JSONL 文件")
	output := flags.String("output", "", "输出指纹库 JSON 文件")
	bankID := flags.String("bank-id", "reference-bank", "指纹库 ID")
	_ = flags.Parse(arguments)
	if *responses == "" || *output == "" {
		flags.Usage()
		os.Exit(2)
	}
	rows, err := modeldetector.ReadRows(*responses)
	if err != nil {
		fatal(err)
	}
	bank, err := modeldetector.BuildBank(rows)
	if err != nil {
		fatal(err)
	}
	data, err := json.Marshal(bank)
	if err != nil {
		fatal(err)
	}
	if err := os.WriteFile(*output, append(data, '\n'), 0o644); err != nil {
		fatal(err)
	}
	summary := modeldetector.EnrollmentBankSummary(bank)
	summary["bank_id"] = *bankID
	summary["output"] = *output
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(summary)
}

func rebuildBank(arguments []string) {
	flags := flag.NewFlagSet("modeldetector rebuild-bank", flag.ExitOnError)
	root := flags.String("root", ".", "ModelDetector 项目目录")
	_ = flags.Parse(arguments)
	server, err := modeldetector.NewServer(*root)
	if err != nil {
		fatal(err)
	}
	if _, err := server.RebuildGlobalBank(); err != nil {
		fatal(err)
	}
	fmt.Println("统一指纹库已重建")
}

func evaluateAstra(arguments []string) {
	flags := flag.NewFlagSet("modeldetector evaluate-astra", flag.ExitOnError)
	root := flags.String("root", ".", "ModelDetector 项目目录")
	jobs := flags.Int("jobs", 1, "并行训练任务数")
	output := flags.String("output", "", "评估结果 JSON 文件")
	_ = flags.Parse(arguments)
	if *output == "" {
		flags.Usage()
		os.Exit(2)
	}
	records, err := modeldetector.EvaluateAstra(*root, *jobs)
	if err != nil {
		fatal(err)
	}
	data, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		fatal(err)
	}
	if err := os.WriteFile(*output, data, 0o644); err != nil {
		fatal(err)
	}
}

func serveStatic(arguments []string) {
	flags := flag.NewFlagSet("modeldetector static", flag.ExitOnError)
	address := flags.String("addr", "127.0.0.1:8080", "HTTP 监听地址")
	root := flags.String("root", "./static", "静态页面目录")
	_ = flags.Parse(arguments)
	fmt.Printf("ModelDetector 静态版：http://%s\n", *address)
	if err := http.ListenAndServe(*address, http.FileServer(http.Dir(*root))); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "ModelDetector:", err)
	os.Exit(1)
}
