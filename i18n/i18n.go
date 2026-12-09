package i18n

import "strings"

type Messages struct {
	SessionReset       string
	AllProvidersFailed string
	ModelUsage         string
	ProviderNotFound   string
	SeeAttachment      string
	Help               string
}

var langs = map[string]Messages{
	"korean": {
		SessionReset:       "세션이 초기화되었습니다.",
		AllProvidersFailed: "모든 AI 제공자에 연결할 수 없습니다. 🔄 이모지를 눌러 재시도할 수 있습니다.",
		ModelUsage:         "사용법: `!model <모델>` 또는 `!model <에이전트> [모델|default]`\n예: `!model gpt-5.5`, `!model claude-sonnet-5-5`, `!model codex`",
		ProviderNotFound:   "provider '%s'를 찾을 수 없습니다.",
		SeeAttachment:      "... (전체 내용은 첨부 파일 참조)",
		Help: "**pigeon-claw 명령어**\n" +
			"| 명령어 | 설명 |\n|---|---|\n" +
			"| `!reset` | 현재 채널 세션 초기화 |\n" +
			"| `!new [agent]` | 새 세션으로 시작 (`~/pigeon-claw-sessions/<에이전트>` 폴더에서) |\n" +
			"| `!cancel` | 처리 중인 요청 + 대기열 취소 (`!cancel all`: Codex 서브에이전트까지) |\n" +
			"| `!compact` | 지금 에이전트 세션을 요약으로 압축해 이후 요청의 토큰 절약 |\n" +
			"| `!update` | 최신 릴리스로 업데이트 후 재시작 |\n" +
			"| `!status` | provider·모델, 처리/대기 현황, 마지막 에러 |\n" +
			"| `!usage` | 에이전트별 사용량 지금 다시 읽기 (평소엔 봇 상태·응답 아래에 표시) |\n" +
			"| `!usage warn on/off` | 80·90·95% 사용량 경고 켜기/끄기 |\n" +
			"| `!model` | 이 채널의 에이전트·모델 선택 (대화는 이어짐) |\n" +
			"| `!claude` `!codex` `!gemini` `[모델]` | 이 채널을 해당 에이전트(와 모델)로 전환 (대화는 넘기지 않음) |\n" +
			"| `!handoff [모델]` | 지금 에이전트가 인계 노트를 써서 그 모델로 넘김 (모델 없이 쓰면 목록) |\n" +
			"| `!session [에이전트]` | 기존 세션을 골라 그대로 이어가기 (다른 에이전트를 지정하면 그 칸만 지정) |\n" +
			"| `!channels` | 이 봇이 응답하는 채널 목록 |\n" +
			"| `!channel add <채널> [mention]` | 이 봇이 응답할 채널 추가 (`remove`로 제거, 재시작 불필요) |\n",
	},
	"japanese": {
		SessionReset:       "セッションがリセットされました。",
		AllProvidersFailed: "すべてのAIプロバイダーに接続できません。🔄 リアクションでリトライできます。",
		ModelUsage:         "使い方: `!model <model>` または `!model <agent> [model|default]`\n例: `!model gpt-5.5`, `!model codex`",
		ProviderNotFound:   "プロバイダー '%s' が見つかりません。",
		SeeAttachment:      "... (全文は添付ファイルを参照)",
		Help: "**pigeon-claw コマンド**\n" +
			"| コマンド | 説明 |\n|---|---|\n" +
			"| `!reset` | セッションリセット |\n" +
			"| `!new [agent]` | 新しいセッションで開始 (`~/pigeon-claw-sessions/<エージェント>` フォルダで) |\n" +
			"| `!cancel` | 実行中のリクエストと待機列をキャンセル (`!cancel all`: Codex のサブエージェントも) |\n" +
			"| `!compact` | 現在のエージェントのセッションを要約に圧縮してトークンを節約 |\n" +
			"| `!update` | 最新リリースに更新して再起動 |\n" +
			"| `!status` | プロバイダー・モデル、処理/待機、最後のエラー |\n" +
			"| `!model` | このチャンネルのエージェント・モデルを選択 (会話は継続) |\n" +
			"| `!claude` `!codex` `!gemini` | このチャンネルのエージェントを切り替え |\n" +
			"| `!handoff [model]` | 引き継ぎノート付きでそのモデルへ切り替え |\n" +
			"| `!channel add <channel>` | 応答するチャンネルを追加 (再起動不要) |\n" +
			"| `!session` | このマシンの既存セッションを選んで継続 |\n",
	},
	"chinese": {
		SessionReset:       "会话已重置。",
		AllProvidersFailed: "无法连接到任何AI提供商。点击 🔄 重试。",
		ModelUsage:         "用法: `!model <model>` 或 `!model <agent> [model|default]`\n例: `!model gpt-5.5`, `!model codex`",
		ProviderNotFound:   "找不到提供商 '%s'。",
		SeeAttachment:      "... (完整内容请参阅附件)",
		Help: "**pigeon-claw 命令**\n" +
			"| 命令 | 说明 |\n|---|---|\n" +
			"| `!reset` | 重置会话 |\n" +
			"| `!new [agent]` | 开始新会话 (在 `~/pigeon-claw-sessions/<代理>` 文件夹中) |\n" +
			"| `!cancel` | 取消当前请求和等待队列 (`!cancel all`: 连同 Codex 子代理) |\n" +
			"| `!compact` | 将当前代理的会话压缩为摘要以节省 token |\n" +
			"| `!update` | 更新到最新版本并重启 |\n" +
			"| `!status` | provider·模型、处理/等待、最近错误 |\n" +
			"| `!model` | 选择此频道的代理和模型 (对话继续) |\n" +
			"| `!claude` `!codex` `!gemini` | 切换此频道的代理 |\n" +
			"| `!handoff [model]` | 附交接说明切换到该模型 |\n" +
			"| `!channel add <channel>` | 添加响应频道 (无需重启) |\n" +
			"| `!session` | 选择本机已有会话并继续 |\n",
	},
	"": defaultMessages,
}

var defaultMessages = Messages{
	SessionReset:       "Session has been reset.",
	AllProvidersFailed: "Unable to connect to any AI provider. React with 🔄 to retry.",
	ModelUsage:         "Usage: `!model <model>` or `!model <agent> [model|default]`\nExample: `!model gpt-5.5`, `!model claude-sonnet-5-5`, `!model codex`",
	ProviderNotFound:   "Provider '%s' not found.",
	SeeAttachment:      "... (see attached file for full content)",
	Help: "**pigeon-claw Commands**\n" +
		"| Command | Description |\n|---|---|\n" +
		"| `!reset` | Reset channel session |\n" +
		"| `!new [agent]` | Start over on a new session, in `~/pigeon-claw-sessions/<agent>` |\n" +
		"| `!cancel` | Cancel the running request and the queue (`!cancel all`: Codex sub-agents too) |\n" +
		"| `!compact` | Compact the current agent's session into a summary, so later requests send fewer tokens |\n" +
		"| `!update` | Update to the latest release and restart |\n" +
		"| `!status` | Providers, models, queue and last error |\n" +
		"| `!usage` | Re-read every agent's usage now (it is always in the bot status and reply footers) |\n" +
		"| `!model` | Pick this channel's agent and model (conversation carries over) |\n" +
		"| `!claude` `!codex` `!gemini` `[model]` | Switch this channel to that agent (and model); no context carried |\n" +
		"| `!handoff [model]` | Hand over to that model with a note from the current agent (no model: pick from a menu) |\n" +
		"| `!session` | Continue one of this machine's Claude/Codex sessions here |\n" +
		"| `!channels` | List the channels this bot answers in |\n" +
		"| `!channel add <channel> [mention]` | Answer in another channel too (`remove` to drop; no restart) |\n",
}

func Get(language string) Messages {
	lang := strings.ToLower(language)
	for key, msgs := range langs {
		if key != "" && strings.Contains(lang, key) {
			return msgs
		}
	}
	return defaultMessages
}
