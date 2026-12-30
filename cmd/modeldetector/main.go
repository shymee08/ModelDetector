package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"

	"modeldetector/internal/engine"
	"modeldetector/internal/handler"
	"modeldetector/internal/infra"
	"modeldetector/internal/service"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "update-bank":
			flags := flag.NewFlagSet("modeldetector update-bank", flag.ExitOnError)
			root := flags.String("root", ".", "ModelDetector 项目目录")
			_ = flags.Parse(os.Args[2:])
			server, err := service.NewManager(*root)
			if err != nil {
				fatal(err)
			}
			if err := server.CheckBankUpdate(context.Background()); err != nil {
				fatal(err)
			}
			status := server.BankStatus()
			if status["source"] == "local" {
				fmt.Println("当前使用本地构建，已暂停更新")
				return
			}
			fmt.Printf("当前指纹库 v%d（%s）\n", status["version"], status["source"])
			return
		case "bank-manifest":
			flags := flag.NewFlagSet("modeldetector bank-manifest", flag.ExitOnError)
			input := flags.String("input", "data/local/unified_bank.json", "待发布的统一指纹库")
			version := flags.Int("version", 0, "指纹库版本（递增正整数）")
			_ = flags.Parse(os.Args[2:])
			manifest, err := infra.NewBankManifest(*input, *version)
			if err != nil {
				fatal(err)
			}
			if err := json.NewEncoder(os.Stdout).Encode(manifest); err != nil {
				fatal(err)
			}
			return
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
	server, err := handler.NewServer(*root)
	if err != nil {
		fatal(err)
	}
	server.StartBankUpdates(context.Background())
	var httpHandler http.Handler = server.Handler()
	if localProbe {
		probeServer, err := handler.NewLocalProbeServer(*root, server)
		if err != nil {
			fatal(err)
		}
		httpHandler = probeServer.Handler()
	}
	fmt.Printf("ModelDetector 已启动：http://%s\n", *address)
	if localProbe {
		fmt.Println("本地 Codex / ZCode 身份探测模式")
	}
	if err := http.ListenAndServe(*address, httpHandler); err != nil {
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
	rows, err := engine.ReadRows(*responses)
	if err != nil {
		fatal(err)
	}
	bank, err := engine.BuildBank(rows)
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
	summary := service.EnrollmentBankSummary(bank)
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
	server, err := service.NewManager(*root)
	if err != nil {
		fatal(err)
	}
	if _, err := server.RebuildGlobalBank(); err != nil {
		fatal(err)
	}
	fmt.Println("本地指纹库已重建，输出到 data/local/unified_bank.json")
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
	records, err := engine.EvaluateAstra(*root, *jobs)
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
	handler, err := handler.StaticHandler(context.Background(), *root)
	if err != nil {
		fatal(err)
	}
	fmt.Printf("ModelDetector 静态版：http://%s\n", *address)
	if err := http.ListenAndServe(*address, handler); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "ModelDetector:", err)
	os.Exit(1)
}
