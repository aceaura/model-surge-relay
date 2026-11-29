package effort

import (
	"encoding/json"
	"strconv"
	"strings"
)

// 双端格式词表(2026-10-10 双端转换设计):入口与上游以规范档(efforts 列表
// 的 value,含 none)桥接——Read 把入口形态读成规范档,Write 把规范档写成
// 上游形态,StripKeys 剥离入口残留键。八种格式覆盖各家线形态:openai 两族
// (纯路径差异)、anthropic 四族(effort/预算/自适应/关思考)、gemini 两族
// (枚举/预算)。入口(下游)词表不收 gemini——gemini 仅作上游协议与上游
// 格式保留,下游适配已删;入口合法集见 ValidEntryFormat。
// 自有数字档(reasoning_level)不入词表:它是网关扩展字段,由 auto 路径
// 直接消费(见 proxyplane.applyReasoningLevel),无需显式格式承载。
const (
	FormatOpenAIChat        = "openai_chat"
	FormatOpenAIResponses   = "openai_responses"
	FormatAnthropicEffort   = "anthropic_effort"
	FormatAnthropicBudget   = "anthropic_budget"
	FormatAnthropicAdaptive = "anthropic_adaptive"
	FormatAnthropicOff      = "anthropic_off"
	FormatGeminiLevel       = "gemini_level"
	FormatGeminiBudget      = "gemini_budget"
)

// formatAliases 存量 effort_format 旧值 → 新词表:读路径归一,落库原值
// 不动(下次保存才写新值),存量配置零迁移。
var formatAliases = map[string]string{
	FormatChatCompletions: FormatOpenAIChat,
	FormatResponses:       FormatOpenAIResponses,
	FormatAnthropic:       FormatAnthropicEffort,
	FormatGemini:          FormatGeminiLevel,
}

// NormalizeFormat 旧值别名映射,新值与空串原样返回。
func NormalizeFormat(raw string) string {
	if a, ok := formatAliases[raw]; ok {
		return a
	}
	return raw
}

// ValidFormat 判定归一后是否属双端词表(空串=auto)。上游(effort_format)
// 用此函数,八种全收(含 gemini)。
func ValidFormat(format string) bool {
	switch NormalizeFormat(format) {
	case FormatAuto, FormatOpenAIChat, FormatOpenAIResponses,
		FormatAnthropicEffort, FormatAnthropicBudget, FormatAnthropicAdaptive,
		FormatAnthropicOff, FormatGeminiLevel, FormatGeminiBudget:
		return true
	}
	return false
}

// ValidEntryFormat 圈定入口(下游,effort_in)词表:auto + 六种非 gemini。
// gemini 不作入口——下游适配已删,gemini 仅保留为上游协议与上游格式;
// 旧值别名归一后判定(legacy "gemini"→gemini_level 同样被入口拒绝)。
func ValidEntryFormat(format string) bool {
	switch NormalizeFormat(format) {
	case FormatAuto, FormatOpenAIChat, FormatOpenAIResponses,
		FormatAnthropicEffort, FormatAnthropicBudget, FormatAnthropicAdaptive,
		FormatAnthropicOff:
		return true
	}
	return false
}

// 上游格式三分类(2026-10-11 映射重设计):分类驱动映射行为与表单填写框
// 显隐——effort 类档位值原样直写协议字段;budget 类档位值经 BudgetOf 换
// 预算 token;off 类无档位,模型思考恒关,命中任何档都落关思考形态。
const (
	CategoryEffort = "effort"
	CategoryBudget = "budget"
	CategoryOff    = "off"
)

// levelVocab 各格式的档词表(2026-10-11 行式映射对设计,官方口径):
// openai 两族 7 值(GPT-6.1 起含 max);anthropic 两族 none+官方 5 档
// (low/medium/high/xhigh/max,关思考不是 effort 值,none 由映射行表达,
// 写上游时按关思考落定);gemini_level none+LOW/HIGH。budget 类右列是
// 数字或 none,off 类无档,均不入表。
var levelVocab = map[string][]string{
	FormatOpenAIChat:        {"none", "minimal", "low", "medium", "high", "xhigh", "max"},
	FormatOpenAIResponses:   {"none", "minimal", "low", "medium", "high", "xhigh", "max"},
	FormatAnthropicEffort:   {"none", "low", "medium", "high", "xhigh", "max"},
	FormatAnthropicAdaptive: {"none", "low", "medium", "high", "xhigh", "max"},
	FormatGeminiLevel:       {"none", "LOW", "HIGH"},
}

// LevelsFor 格式 → 档词表;budget/off/auto/未知值回 nil。
func LevelsFor(format string) []string {
	return levelVocab[NormalizeFormat(format)]
}

// CategoryOf 上游格式 → 三分类;归一后判定,auto/未知值回空串。
func CategoryOf(format string) string {
	switch NormalizeFormat(format) {
	case FormatOpenAIChat, FormatOpenAIResponses, FormatAnthropicEffort,
		FormatAnthropicAdaptive, FormatGeminiLevel:
		return CategoryEffort
	case FormatAnthropicBudget, FormatGeminiBudget:
		return CategoryBudget
	case FormatAnthropicOff:
		return CategoryOff
	}
	return ""
}

// 关思考落定(0 档在 anthropic 族上游的写法):空=disabled 标准写法;
// between_tools=Sonnet 5.5 顶替 disabled(整对象替换,不收附加字段);
// omit=不写(上游思考恒开不可关,0 档由不声明承担)。
const (
	OffDisabled     = ""
	OffBetweenTools = "between_tools"
	OffOmit         = "omit"
)

// ValidOff 判定关思考落定取值。
func ValidOff(off string) bool {
	switch off {
	case OffDisabled, OffBetweenTools, OffOmit:
		return true
	}
	return false
}

// budgetTable 档位值 → 预算 token 内置映射;表外档位回 4000(medium 档),
// 与 kiro fake-reasoning 默认预算同口径。
var budgetTable = map[string]int{
	"low":    1024,
	"medium": 4000,
	"high":   10000,
	"xhigh":  20000,
	"max":    32000,
}

// BudgetOf 取档位的预算 token:模型覆盖优先,否则内置表,未命中回 4000。
func BudgetOf(value string, overrides map[string]int) int {
	if n, ok := overrides[value]; ok && n > 0 {
		return n
	}
	if n, ok := budgetTable[value]; ok {
		return n
	}
	return 4000
}

// ClampBudget 预算钳到 < max_tokens;max_tokens 未声明或 ≤1024 时不钳
// (钳了会低于协议下限 1024)。
func ClampBudget(n, maxTokens int) int {
	if maxTokens > 1024 && n >= maxTokens {
		return maxTokens - 1
	}
	return n
}

// Read 按入口格式从上行体读规范档;读不到回 "",false(回退链由调用方接)。
// 预算类按 BudgetOf 区间反查(就低钳制,见 tierByBudget);anthropic_off 认
// disabled/between_tools 为 none。字符串类读出的原始值由调用方接 Coerce
// 矫正进声明表。入口词表不收 gemini(见 ValidEntryFormat),gemini 形态
// 不再有入口读取路径。
func Read(format string, body map[string]any, list []Entry, budgets map[string]int) (string, bool) {
	switch NormalizeFormat(format) {
	case FormatOpenAIChat:
		s, ok := body["reasoning_effort"].(string)
		return s, ok && s != ""
	case FormatOpenAIResponses:
		s, ok := existing(body, "reasoning")["effort"].(string)
		return s, ok && s != ""
	case FormatAnthropicEffort:
		s, ok := existing(body, "output_config")["effort"].(string)
		return s, ok && s != ""
	case FormatAnthropicBudget:
		thinking := existing(body, "thinking")
		if thinking["type"] != "enabled" {
			return "", false
		}
		n, ok := asInt(thinking["budget_tokens"])
		if !ok {
			return "", false
		}
		return tierByBudget(n, list, budgets)
	case FormatAnthropicAdaptive:
		if existing(body, "thinking")["type"] != "adaptive" {
			return "", false
		}
		s, ok := existing(body, "output_config")["effort"].(string)
		return s, ok && s != ""
	case FormatAnthropicOff:
		switch existing(body, "thinking")["type"] {
		case "disabled", "between_tools":
			return "none", true
		}
		return "", false
	}
	return "", false
}

// Write 按上游格式把规范档写进上行体;none 语义随格式:openai 族原样写、
// gemini 族不动体、anthropic 载档三格式按 off 落定;anthropic_off 是无档位
// 类(模型思考恒关),命中任何档都落关思考形态。
// format=auto 委托 Apply(出站协议内置映射),与改动前逐字一致。
func Write(format, protocol string, body map[string]any, value string, off string, budgets map[string]int, maxTokens int) {
	switch NormalizeFormat(format) {
	case FormatAuto:
		// 旧行为逐字保留(none→thinking disabled);仅当显式配置了关思考
		// 落定(off 为新字段,空=disabled 与旧行为等价)才按 off 接管 none。
		if protocol == "anthropic" && value == "none" && off != OffDisabled {
			writeOff(body, off)
			return
		}
		Apply(protocol, body, value)
	case FormatOpenAIChat:
		body["reasoning_effort"] = value
	case FormatOpenAIResponses:
		sub(body, "reasoning")["effort"] = value
	case FormatAnthropicEffort:
		if value == "none" {
			writeOff(body, off)
			return
		}
		sub(body, "output_config")["effort"] = value
	case FormatAnthropicBudget:
		if value == "none" {
			writeOff(body, off)
			return
		}
		thinking := sub(body, "thinking")
		thinking["type"] = "enabled"
		thinking["budget_tokens"] = ClampBudget(budgetValue(value, budgets), maxTokens)
	case FormatAnthropicAdaptive:
		if value == "none" {
			writeOff(body, off)
			return
		}
		sub(body, "thinking")["type"] = "adaptive"
		sub(body, "output_config")["effort"] = value
	case FormatAnthropicOff:
		// 无档位类:模型思考恒关,命中任何档(含矫正后)都落关思考形态;
		// 未命中不走到这里(调用方未命中即返回),协议默认不开思考。
		writeOff(body, off)
	case FormatGeminiLevel:
		if value == "none" {
			return
		}
		thinkingConfig(body)["thinkingLevel"] = strings.ToUpper(value)
	case FormatGeminiBudget:
		if value == "none" {
			return
		}
		thinkingConfig(body)["thinkingBudget"] = ClampBudget(budgetValue(value, budgets), maxTokens)
	}
}

// StripKeys 剥离入口格式写过的键;openai_responses 只删 reasoning.effort
// 保留兄弟键(summary 等);删空的中层对象一并清理;auto 为 no-op
// (现状透传不破坏)。
func StripKeys(format string, body map[string]any) {
	switch NormalizeFormat(format) {
	case FormatOpenAIChat:
		delete(body, "reasoning_effort")
	case FormatOpenAIResponses:
		reasoning := existing(body, "reasoning")
		delete(reasoning, "effort")
		cleanEmpty(body, "reasoning")
	case FormatAnthropicEffort:
		output := existing(body, "output_config")
		delete(output, "effort")
		cleanEmpty(body, "output_config")
	case FormatAnthropicBudget:
		thinking := existing(body, "thinking")
		delete(thinking, "type")
		delete(thinking, "budget_tokens")
		cleanEmpty(body, "thinking")
	case FormatAnthropicAdaptive:
		thinking := existing(body, "thinking")
		delete(thinking, "type")
		cleanEmpty(body, "thinking")
		output := existing(body, "output_config")
		delete(output, "effort")
		cleanEmpty(body, "output_config")
	case FormatAnthropicOff:
		thinking := existing(body, "thinking")
		delete(thinking, "type")
		cleanEmpty(body, "thinking")
	}
}

// StripAll 清除体里全部已知档位键(八格式并集;reasoning_level 由调用方删):
// 映射写入前统一清场——客户端残留的旧形态字段不得与新写入字段并存污染
// 上行(2026-10-11 用户硬性要求:先清原档位参数再写新档)。兄弟键保留
// (reasoning.summary、output_config/thinking 其他键、thinking.display 等),
// 删空的中层对象一并清理。
func StripAll(body map[string]any) {
	delete(body, "reasoning_effort")
	reasoning := existing(body, "reasoning")
	delete(reasoning, "effort")
	cleanEmpty(body, "reasoning")
	output := existing(body, "output_config")
	delete(output, "effort")
	cleanEmpty(body, "output_config")
	thinking := existing(body, "thinking")
	delete(thinking, "type")
	delete(thinking, "budget_tokens")
	cleanEmpty(body, "thinking")
	if generation := existing(body, "generationConfig"); len(generation) > 0 {
		tc := existing(generation, "thinkingConfig")
		delete(tc, "thinkingLevel")
		delete(tc, "thinkingBudget")
		if len(tc) == 0 {
			delete(generation, "thinkingConfig")
		}
		if len(generation) == 0 {
			delete(body, "generationConfig")
		}
	}
}

// writeOff 0 档在 anthropic 族的落定写法。
func writeOff(body map[string]any, off string) {
	switch off {
	case OffOmit:
		return
	case OffBetweenTools:
		// between_tools 不收附加字段:整对象替换而非合并。
		body["thinking"] = map[string]any{"type": "between_tools"}
	default:
		sub(body, "thinking")["type"] = "disabled"
	}
}

// tierByBudget 预算数反查声明行(2026-10-11 行式映射对):行 Name 为数字串时
// 直接作阈值(下游 budget 左列),否则回退 BudgetOf(兼容存量/auto 档名行);
// 钳到预算不超过请求数的最高档,低于最小档取最小档(就低不就高,与 Coerce
// 同原则)。返回命中行的 Name,由 Coerce 映射出上行值;无非 none 行回未命中。
func tierByBudget(n int, list []Entry, budgets map[string]int) (string, bool) {
	best, bestB := "", -1
	lowest, lowestB := "", 1<<30
	for _, e := range list {
		if strings.EqualFold(strings.TrimSpace(e.Name), "none") {
			continue
		}
		b := BudgetOf(e.Value, budgets)
		if v, err := strconv.Atoi(strings.TrimSpace(e.Name)); err == nil && v > 0 {
			b = v
		}
		if b <= n && b > bestB {
			best, bestB = e.Name, b
		}
		if b < lowestB {
			lowest, lowestB = e.Name, b
		}
	}
	if best != "" {
		return best, true
	}
	if lowest != "" {
		return lowest, true
	}
	return "", false
}

// budgetValue 上行值 → 预算 token:数字串直用(行式映射对右列),档名走
// 模型覆盖/内置表(兼容存量与 auto)。
func budgetValue(value string, budgets map[string]int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && n > 0 {
		return n
	}
	return BudgetOf(value, budgets)
}

// sub 取(必要时建)body 下的对象键,供写路径深合并。
func sub(body map[string]any, key string) map[string]any {
	if m, ok := body[key].(map[string]any); ok {
		return m
	}
	m := map[string]any{}
	body[key] = m
	return m
}

// existing 取 body 下已存在的对象键;不存在回 nil map(读/剥离路径不建键)。
func existing(body map[string]any, key string) map[string]any {
	m, _ := body[key].(map[string]any)
	return m
}

// cleanEmpty 中层对象删空后整键清理,避免上行留空壳。
func cleanEmpty(body map[string]any, key string) {
	if m, ok := body[key].(map[string]any); ok && len(m) == 0 {
		delete(body, key)
	}
}

// thinkingConfig 取(必要时建)generationConfig.thinkingConfig,供 gemini 上游写路径。
func thinkingConfig(body map[string]any) map[string]any {
	generation, ok := body["generationConfig"].(map[string]any)
	if !ok {
		generation = map[string]any{}
		body["generationConfig"] = generation
	}
	thinking, ok := generation["thinkingConfig"].(map[string]any)
	if !ok {
		thinking = map[string]any{}
		generation["thinkingConfig"] = thinking
	}
	return thinking
}

// asInt JSON 数(float64/int/json.Number)取整值;非数回 false。
func asInt(v any) (int, bool) {
	switch t := v.(type) {
	case float64:
		return int(t), true
	case int:
		return t, true
	case json.Number:
		if f, err := t.Float64(); err == nil {
			return int(f), true
		}
	}
	return 0, false
}

// BodyMaxTokens 从上行体取输出上限字段供预算钳制:anthropic/openai 族看
// 顶层 max_tokens,gemini 看 generationConfig.maxOutputTokens;未声明回 0
// (不钳)。
func BodyMaxTokens(protocol string, body map[string]any) int {
	if protocol == "gemini" {
		generation, _ := body["generationConfig"].(map[string]any)
		n, _ := asInt(generation["maxOutputTokens"])
		return n
	}
	n, _ := asInt(body["max_tokens"])
	return n
}
