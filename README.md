# ModelDetector

[GitHub - shymee08/ModelDetector](https://github.com/shymee08/ModelDetector)

ModelDetector 是一个本地运行的主动模型归因工具。它通过三条独立的长整数生成挑战提取多视角输出指纹，在统一候选库中自动判断模型家族和具体版本，并对未收录的库外模型自动拒绝归因。

## 运行

### Go 后端版

需要 Go 1.23 或更高版本。

```sh
go run ./cmd/modeldetector
```

页面地址为 `http://127.0.0.1:7860/`。也可以先构建独立可执行文件：

```sh
go build -o modeldetector ./cmd/modeldetector
./modeldetector
```

本地 Codex / ZCode 身份探测模式使用 `./modeldetector probe`（或 `go run ./cmd/modeldetector probe`）。该模式读取本机客户端配置并调用相应 CLI；ZCode 模型记录查询还需要系统提供 `sqlite3` 命令。

### 纯静态浏览器本地版（GitHub Pages）

`static/index.html` 是不依赖后端的手动测试版本，特征提取、归因计算和指纹库读取都在浏览器本地完成：

```sh
go run ./cmd/modeldetector static
```

## 指纹库自动更新

程序跟随 [main](https://github.com/shymee08/ModelDetector/tree/main)，识别库在 [fingerprints](https://github.com/shymee08/ModelDetector/tree/fingerprints) 分支独立发布。客户端只下载版本清单和新版统一库。程序、评分器和原始采集记录都不会随库更新。新模型需要维护者先采集、验证并发布。

| 入口 | 何时检查 | 查看当前库 |
| --- | --- | --- |
| Go 网页版 | 启动时后台检查，随后每 24 小时一次 | 「指纹库管理」→「当前识别库」，可点「检查更新」 |
| `probe`、`启动.command` 和本机 `static` 服务 | 同上 | 探测模式使用相同的本地缓存，静态页显示当前版本 |
| Codex Guard 0.1.9 起 | 使用时后台检查，每 24 小时最多一次 | 插件仪表盘或 `node scripts/guard.mjs doctor` |

仓库为私有。已在本机运行过 `gh auth login` 且有读取权限即可，也可以设置只读的 `GH_TOKEN` 或 `GITHUB_TOKEN`。更新器只向 GitHub 发起读取请求，浏览器不接触凭据。无网络或无权限时仍可使用最近通过校验的库或内置版本。设置 `MODELDETECTOR_AUTO_UPDATE=0` 可关闭后台检查。手动检查并安装新版本可运行以下命令。

```sh
go run ./cmd/modeldetector update-bank
```

下载后会检查版本号、大小、SHA-256、模型列表、推理参数和试算结果。校验通过后才原子写入缓存，当前服务后续请求使用新库。已打开的其他进程在下次检查或重启时读取新版。独立部署的静态文件没有 GitHub 凭据，需在部署时更新数据。GitHub Pages 工作流仅在仓库已启用 Pages 时运行，从 `fingerprints` 取库并校验。

### 添加新模型并发布

1. 在 Go 网页的「指纹库管理」选择训练库，用可信渠道采集新模型指纹。采集后会重建本地统一库。需要手动重建时可执行 `go run ./cmd/modeldetector rebuild-bank`。
2. 用独立样本验证新模型和相近版本，核对原有模型没有遗漏。本地训练使用本机的参考回答，下载的推理库无法还原别处采集的原始样本。
3. 在有仓库写权限的机器上运行发布脚本。下面以从 v1 升级到 v2 为例，需要 Git、Go、Node.js 18+ 及 Bash。

```sh
./scripts/publish-bank.sh 2
```

脚本读取 `data/local/unified_bank.json`，也可用第二个参数指定文件。版本号必须递增。脚本只在 `fingerprints` 分支提交 `manifest.json` 和 `unified_bank.json`，不切换工作区分支。更正已发布的错误版本时，可用更高版本号重新发布上一份可靠的文件。

**本地训练保护**　新采集的回答、训练库和自建统一库保存在 Git 忽略的 `data/local/`。本地统一库存在时优先使用它并暂停更新。要恢复自动更新，请将 `data/local/unified_bank.json` 移到备份位置并重启服务，训练记录仍可保留。旧版用户如果手动改过 `data/unified_bank.json`，也会按自建库处理，需先备份并恢复内置文件。插件使用单独的缓存。

## 使用

- **手动测试**：复制三条挑战，分别发送给同一个待测模型，再粘贴每次完整输出。
- **API 自动测试**：填写 Base URL、API Key、模型名及并发数（默认 `3`）。程序会自动尝试 OpenAI Chat Completions 与 Anthropic Messages 格式，以三份有效回答为目标并发完成归因。
- **指纹库管理**：可以新建指纹库，或通过 API 为现有指纹库添加模型指纹。

API Key 只用于当前页面发起请求，不写入磁盘。

### 如何理解“暂不归因”

默认平衡档要求最终首选的概率至少为 46%，同时至少是次选的 1.65 倍、未知来源的 1.40 倍。页面会列出每项的实际值和判定结果。

### 相邻版本的评分

所有候选共用原有的多模型评分和拒判规则。建库时按真实推理档位处理参考样本，保留同题、同档数据供基础算法学习版本差异。推理时只读取有效数字序列，用户无需提供档位或待测型号。没有单独重分配 Astra 两个版本的概率，也没有按覆盖率或近似平局追加复核。

当 GPT-6.2 Astra 与 GPT-6.3 Astra 交替排在第一时，请先确认同一模型和推理强度下的三条独立回答均已计入。向项目反馈时可以使用“复制诊断摘要”，并另附推理强度和客户端版本。摘要只包含候选、概率、判定条件和有效回答统计，不包含数字序列、接口地址或密钥。

用 `go run ./cmd/modeldetector evaluate-astra --output astra_oof.json` 可在本地按环境分三折重建指纹库，分别评估保留和移除目标版本时的表现。评估使用已有参考数据，不调用模型服务或修改使用中的指纹库。

单库构建与统一库重建命令：

```sh
mkdir -p data/local
go run ./cmd/modeldetector build-bank --responses data/gpt_reference.jsonl --output data/local/example_bank.json
go run ./cmd/modeldetector rebuild-bank
```

## 内置指纹库 v1（2 大家族 · 23 个模型）

```text
gpt-5.4
gpt-5.5
gpt-5.6-sol
gpt-5.6-terra
gpt-5.6-luna
gpt-6-astra
gpt-6-sol
gpt-6-luna
gpt-6.1-sol
gpt-6.1-terra
gpt-6.2-astra
gpt-6.2-sol
gpt-6.3-astra
claude-haiku-4-5-20251001
claude-haiku-5-5
claude-sonnet-4-6
claude-sonnet-5
claude-sonnet-5-5
claude-opus-4-6
claude-opus-4-7
claude-opus-4-8
claude-opus-5
claude-opus-5-5
```

GPT 采集自官方订阅 Codex，Claude 采集自 [OAIPro](https://api.oaipro.com/)。

## 项目结构

```text
cmd/modeldetector/         Go 命令入口（服务、建库、评估与静态服务的参数解析与组装）
assets.go                 根目录内置指纹库清单嵌入（go:embed data/manifest.json）
internal/model/           共享数据结构（配置、分析参数、发布清单）与通用取值工具
internal/engine/          纯算法引擎：推理（inference.go）、训练建库（training.go）、归因门面与挑战（fingerprint.go）、Astra 评估（evaluation.go）
internal/infra/           基础设施：上游模型 HTTP 客户端（upstream.go）、JSONL 与原子文件读写（storage.go）、GitHub 下载与发布试算校验（release.go）
internal/service/         业务服务：指纹库配置与统一库管理、更新状态机（manager.go、bank_update.go）、测试与指纹录入编排（enrollment.go）
internal/handler/         HTTP 接入：路由与页面模板（server.go）、静态站服务（static.go）、Codex / ZCode 本地身份探测接口（local_probe.go）
scripts/publish-bank.sh 独立发布指纹库
data/                   初始训练样本与离线快照
data/local/             个人训练数据与自建库（不提交）
data/.updates/          下载的发布版本缓存（不提交）
static/                 纯静态页面与浏览器本地推理核心 (fingerprint-core.js)
templates/              页面模板
codex-plugin/           Codex Guard 插件及其 JavaScript 运行资产
```

## 声明

测试结果仅供参考，并非判断模型的决定性证据。

若待测模型不在指纹库中或置信度不足，系统将拒绝归因。`gpt-6.1-sol` 与 `gpt-6-astra` 的输出分布非常接近，两者之间的分辨结果可能不准确（在高推理强度下尤为明显），请谨慎参考。Claude Code 的系统提示词会影响模型偏好，测试结果存在较大偏差，建议不要在 Claude Code 中测试。

## 致谢

感谢 [hanlinwenyuan/hlwy-ai-checker](https://github.com/hanlinwenyuan/hlwy-ai-checker)。该项目较早将语言模型的随机数字生成偏差用于第三方 API 渠道一致性检查，为 ModelDetector 提供了重要参考。

[LINUX DO](https://linux.do/)
