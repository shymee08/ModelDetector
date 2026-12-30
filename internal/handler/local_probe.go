package handler

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"modeldetector/internal/engine"
	mdl "modeldetector/internal/model"
)

const localProbeURL = "http://127.0.0.1:7860"

type localProbeState struct {
	Running bool   `json:"running"`
	Done    int    `json:"done"`
	Error   string `json:"error"`
	History []any  `json:"history"`
}

type LocalProbeServer struct {
	root      string
	server    *Server
	history   string
	home      string
	zcodeRoot string
	node      string
	codex     string
	mu        sync.Mutex
	states    map[string]*localProbeState
	mux       *http.ServeMux
}

func NewLocalProbeServer(root string, server *Server) (*LocalProbeServer, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	probe := &LocalProbeServer{
		root: root, server: server, history: filepath.Join(root, ".identity.json"), home: home,
		zcodeRoot: "/Applications/ZCode.app/Contents/Resources",
		states: map[string]*localProbeState{
			"Codex": {History: []any{}}, "ZCode": {History: []any{}},
		},
	}
	probe.node, _ = exec.LookPath("node")
	if probe.node == "" {
		matches, _ := filepath.Glob(filepath.Join(home, ".nvm", "versions", "node", "*", "bin", "node"))
		sort.Strings(matches)
		if len(matches) > 0 {
			probe.node = matches[len(matches)-1]
		} else {
			probe.node = "node"
		}
	}
	probe.codex, _ = exec.LookPath("codex")
	if probe.codex == "" {
		probe.codex = "/Applications/ChatGPT.app/Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex"
	}
	if data, err := os.ReadFile(probe.history); err == nil {
		var records map[string][]any
		if json.Unmarshal(data, &records) == nil {
			for client, history := range records {
				if state := probe.states[client]; state != nil && history != nil {
					state.History = history
				}
			}
		}
	}
	probe.mux = http.NewServeMux()
	probe.mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(identityPage))
	})
	probe.mux.HandleFunc("GET /status", probe.handleStatus)
	probe.mux.HandleFunc("POST /probe/{target}", probe.handleProbe)
	return probe, nil
}

func (p *LocalProbeServer) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		if r.Host != "127.0.0.1:7860" || (r.Method == http.MethodPost && (r.Header.Get("Origin") != localProbeURL || r.Header.Get("X-Probe") != "1")) {
			http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
			return
		}
		p.mux.ServeHTTP(w, r)
	})
}

func (p *LocalProbeServer) selection(client string) (string, string, error) {
	if client == "Codex" {
		file, err := os.Open(filepath.Join(p.home, ".codex", "config.toml"))
		if err != nil {
			return "", "", err
		}
		defer file.Close()
		provider := "openai"
		model := ""
		scanner := bufio.NewScanner(file)
		for scanner.Scan() {
			key, value, ok := strings.Cut(strings.TrimSpace(scanner.Text()), "=")
			if !ok {
				continue
			}
			value = strings.Trim(strings.TrimSpace(strings.SplitN(value, "#", 2)[0]), "\"'")
			switch strings.TrimSpace(key) {
			case "model":
				model = value
			case "model_provider":
				provider = value
			}
		}
		if err := scanner.Err(); err != nil {
			return "", "", err
		}
		if model == "" {
			return "", "", errors.New("请先在 Codex 中选择模型")
		}
		return provider, model, nil
	}
	rows, err := querySQLite(filepath.Join(p.home, ".zcode", "v2", "tasks-index.sqlite"),
		"select model from tasks where deleted=0 and model like '%/%' order by updated_at desc limit 1")
	if err != nil {
		return "", "", err
	}
	if len(rows) == 0 || mdl.StringValue(rows[0]["model"]) == "" {
		return "", "", errors.New("请先在 ZCode 中选择模型并发送一条消息")
	}
	parts := strings.SplitN(mdl.StringValue(rows[0]["model"]), "/", 2)
	if len(parts) != 2 {
		return "", "", errors.New("ZCode 模型配置格式异常")
	}
	return parts[0], parts[1], nil
}

func querySQLite(path, query string) ([]map[string]any, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	uri := "file://" + filepath.ToSlash(path) + "?mode=ro"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "sqlite3", "-json", uri, query)
	output, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("读取本地客户端数据失败：%w", err)
	}
	if len(bytes.TrimSpace(output)) == 0 {
		return []map[string]any{}, nil
	}
	var rows []map[string]any
	if err := json.Unmarshal(output, &rows); err != nil {
		return nil, err
	}
	return rows, nil
}

func (p *LocalProbeServer) runZCode(directory, prompt string) (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, p.node, filepath.Join(p.zcodeRoot, "glm/zcode.cjs"),
		"--mode", "guarded", "--no-color", "--json", "--disallowed-tools", "Bash,Edit,Write,Read,Task,WebFetch,WebSearch", "-p", prompt)
	command.Dir = directory
	command.Env = append(os.Environ(),
		"ZCODE_BUILTIN_PROVIDER_CONFIG_FILE="+filepath.Join(p.zcodeRoot, "config/provider/zcode-builtin.json"),
		"ZCODE_BUILTIN_PROVIDER_BUNDLED_CONFIG_FILE="+filepath.Join(p.zcodeRoot, "config/provider/zcode-builtin.json"))
	output, err := command.Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		return "", "", err
	}
	var data map[string]any
	if err := json.Unmarshal(output, &data); err != nil {
		return "", "", err
	}
	sessionID := mdl.StringValue(data["sessionId"])
	if sessionID == "" {
		return "", "", errors.New("客户端返回格式异常")
	}
	escaped := strings.ReplaceAll(sessionID, "'", "''")
	rows, err := querySQLite(filepath.Join(p.home, ".zcode", "cli", "db", "db.sqlite"), fmt.Sprintf(
		"select model_id from model_usage where session_id='%s' and query_source='main_turn' and status='completed' order by started_at desc limit 1", escaped))
	if err != nil {
		return "", "", err
	}
	if len(rows) == 0 {
		return "", "", errors.New("未找到本轮调用记录")
	}
	return mdl.StringValue(rows[0]["model_id"]), mdl.StringValue(data["response"]), nil
}

func (p *LocalProbeServer) sample(client, model string, challenge map[string]any) (string, map[string]any, error) {
	directory, err := os.MkdirTemp("", "modeldetector-probe-")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(directory)
	text := ""
	if client == "ZCode" {
		model, text, err = p.runZCode(directory, mdl.StringValue(challenge["prompt"]))
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
		defer cancel()
		command := exec.CommandContext(ctx, p.codex, "exec", "--ephemeral", "--skip-git-repo-check", "-s", "read-only", "-m", model, "-")
		command.Dir = directory
		command.Stdin = strings.NewReader(mdl.StringValue(challenge["prompt"]))
		output, runErr := command.Output()
		if runErr != nil {
			if ctx.Err() != nil {
				err = ctx.Err()
			} else {
				err = runErr
			}
		} else {
			text = string(output)
		}
	}
	if err != nil {
		return "", nil, err
	}
	return model, map[string]any{"text": text, "expected_count": challenge["expected_count"]}, nil
}

func (p *LocalProbeServer) probe(client string) {
	state := p.states[client]
	setError := func(err error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		if errors.Is(err, context.DeadlineExceeded) {
			state.Error = "请求超时，请重试"
		} else {
			state.Error = err.Error()
		}
	}
	model := ""
	var err error
	if client == "Codex" {
		_, model, err = p.selection(client)
		if err != nil {
			setError(err)
			p.mu.Lock()
			state.Running = false
			p.mu.Unlock()
			return
		}
	}
	type reply struct {
		model  string
		output map[string]any
		err    error
	}
	challenges := engine.GenerateChallenges(3)
	replies := make(chan reply, len(challenges))
	var workers sync.WaitGroup
	for _, challenge := range challenges {
		workers.Add(1)
		go func(challenge map[string]any) {
			defer workers.Done()
			usedModel, output, sampleErr := p.sample(client, model, challenge)
			replies <- reply{usedModel, output, sampleErr}
			if sampleErr == nil {
				p.mu.Lock()
				state.Done++
				p.mu.Unlock()
			}
		}(challenge)
	}
	workers.Wait()
	close(replies)
	outputs := make([]map[string]any, 0, len(challenges))
	models := make(map[string]struct{})
	for reply := range replies {
		if reply.err != nil && err == nil {
			err = reply.err
		}
		if reply.err == nil {
			models[reply.model] = struct{}{}
			outputs = append(outputs, reply.output)
		}
	}
	if err == nil && len(models) != 1 {
		err = errors.New("本轮调用了不同模型，无法合并")
	}
	if err == nil {
		var result map[string]any
		result, err = p.server.manager.AnalyzeWithBank(outputs)
		if err == nil {
			if mdl.IntValue(result["used_outputs"]) != 3 {
				err = errors.New("有效回答不足 3 份，请重试")
			} else {
				for usedModel := range models {
					model = usedModel
				}
				record := map[string]any{
					"model": model, "identity": result["accepted_model"], "score": result["probability"],
					"timestamp": time.Now().UnixMilli(), "candidate": result["prediction"],
				}
				p.mu.Lock()
				state.History = append([]any{record}, state.History...)
				if len(state.History) > 10 {
					state.History = state.History[:10]
				}
				err = p.saveHistoryLocked()
				p.mu.Unlock()
			}
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			state.Error = "请求超时，请重试"
		} else {
			state.Error = err.Error()
		}
	}
	state.Running = false
}

func (p *LocalProbeServer) saveHistoryLocked() error {
	records := make(map[string]any, len(p.states))
	for client, state := range p.states {
		records[client] = state.History
	}
	data, err := json.Marshal(records)
	if err != nil {
		return err
	}
	temporary := filepath.Join(p.root, ".identity.tmp")
	if err := os.WriteFile(temporary, data, 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, p.history)
}

func (p *LocalProbeServer) handleStatus(w http.ResponseWriter, _ *http.Request) {
	p.mu.Lock()
	response := make(map[string]any, len(p.states))
	for client, state := range p.states {
		response[client] = map[string]any{"running": state.Running, "done": state.Done, "error": state.Error, "history": state.History}
	}
	p.mu.Unlock()
	for _, client := range []string{"Codex", "ZCode"} {
		_, configured, err := p.selection(client)
		if err != nil {
			configured = "未读取到"
		}
		response[client].(map[string]any)["configured"] = configured
	}
	writeJSON(w, http.StatusOK, response)
}

func (p *LocalProbeServer) handleProbe(w http.ResponseWriter, r *http.Request) {
	target := r.PathValue("target")
	if target != "all" && target != "Codex" && target != "ZCode" {
		http.NotFound(w, r)
		return
	}
	p.mu.Lock()
	for _, client := range []string{"Codex", "ZCode"} {
		if (target == "all" || target == client) && !p.states[client].Running {
			state := p.states[client]
			state.Running, state.Done, state.Error = true, 0, ""
			go p.probe(client)
		}
	}
	p.mu.Unlock()
	writeJSON(w, http.StatusAccepted, map[string]any{})
}

const identityPage = `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>ModelDetector 本地身份探测</title><style>
body{font:15px/1.6 system-ui,sans-serif;max-width:980px;margin:40px auto;padding:0 20px;color:#20242a;background:#f6f7f9}h1{font-size:26px}.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(300px,1fr));gap:18px}.card{background:white;border:1px solid #dde1e6;border-radius:12px;padding:20px}button{background:#20242a;color:white;border:0;border-radius:7px;padding:9px 16px;cursor:pointer}button:disabled{opacity:.5}.muted{color:#69717d}.error{color:#b42318}.record{border-top:1px solid #eee;padding:8px 0}code{word-break:break-all}
</style></head><body><h1>ModelDetector 本地身份探测</h1><p class="muted">直接调用本机 Codex / ZCode，三次回答全部有效且实际模型一致时才生成记录。</p>
<p><button id="all">探测全部客户端</button> <span id="message" class="muted"></span></p><main class="grid" id="clients"></main>
<script>
const clients=['Codex','ZCode'];
async function refresh(){const r=await fetch('/status',{cache:'no-store'});if(!r.ok)return;const data=await r.json();document.getElementById('clients').innerHTML=clients.map(name=>{const s=data[name];return '<section class="card"><h2>'+name+'</h2><p>配置模型：<code>'+escapeHtml(s.configured)+'</code></p><p>'+(s.running?'正在探测：'+s.done+'/3':'空闲')+'</p><p class="error">'+escapeHtml(s.error)+'</p><button onclick="probe(\''+name+'\')" '+(s.running?'disabled':'')+'>开始探测</button><h3>最近记录</h3>'+(s.history.length?s.history.map(x=>'<div class="record"><strong>'+escapeHtml(x.model)+'</strong><br>归因：'+escapeHtml(x.identity||x.candidate||'拒绝归因')+' · 概率 '+(Number(x.score)*100).toFixed(2)+'%<br><span class="muted">'+new Date(x.timestamp).toLocaleString()+'</span></div>').join(''):'<p class="muted">暂无记录</p>')+'</section>'}).join('')}
function escapeHtml(value){return String(value??'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]))}
async function probe(target){const r=await fetch('/probe/'+target,{method:'POST',headers:{Origin:location.origin,'X-Probe':'1'}});document.getElementById('message').textContent=r.ok?'已启动探测':'启动失败';refresh()}
document.getElementById('all').onclick=()=>probe('all');refresh();setInterval(refresh,1000);
</script></body></html>`
