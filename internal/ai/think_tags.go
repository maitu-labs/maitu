package ai

import "strings"

// 正文里夹带的思考块（v6 尾项）。
//
// 部分自部署模型（vLLM / SGLang / Ollama 没开推理解析时的 Qwen3、DeepSeek-R1 蒸馏版、MiniMax 等）把思考过程写进
// content，用 <think>…</think> 包起来；还有一类模型的对话模板已经在提示末尾预填了 <think>，输出里只有结尾的
// </think>。这些思考内容不显示给用户：非流式按整段剥掉（SplitThink），流式用 thinkFilter 边收边剥，
// 标签被拆在两个分块之间也能认出。剥下来的思考当作 reasoning 处理（存进会话历史、按规则回传）。

const (
	thinkOpen  = "<think>"
	thinkClose = "</think>"
)

// SplitThink 把正文里的思考块剥出来：成对的 <think>…</think> 去掉；只有开头没有结尾的（输出被截断）从
// <think> 起全部算思考；前面没有 <think> 的孤立 </think>（模板预填了开头）之前的全部算思考。
// 返回去掉思考后的正文（剥过思考时去掉正文开头的空白）与思考内容。
func SplitThink(content string) (visible, thought string) {
	if !strings.Contains(content, thinkOpen) && !strings.Contains(content, thinkClose) {
		return content, ""
	}
	var out, th strings.Builder
	rest := content
	for rest != "" {
		open, end := strings.Index(rest, thinkOpen), strings.Index(rest, thinkClose)
		switch {
		case end >= 0 && (open < 0 || end < open):
			// 孤立的 </think>：之前的正文（包括已经收下的）都是思考。
			th.WriteString(out.String())
			th.WriteString(rest[:end])
			out.Reset()
			rest = rest[end+len(thinkClose):]
		case open >= 0:
			out.WriteString(rest[:open])
			rest = rest[open+len(thinkOpen):]
			if end = strings.Index(rest, thinkClose); end < 0 {
				th.WriteString(rest) // 没有结尾：被截断的思考
				rest = ""
			} else {
				th.WriteString(rest[:end])
				rest = rest[end+len(thinkClose):]
			}
		default:
			out.WriteString(rest)
			rest = ""
		}
	}
	return strings.TrimLeft(out.String(), " \t\r\n"), strings.TrimSpace(th.String())
}

// hasThinkTag 报告正文里是否夹带思考块（部分自部署模型把思考写进 content）。
func hasThinkTag(content string) bool {
	return strings.Contains(content, thinkOpen) || strings.Contains(content, thinkClose)
}

// thinkFilter 是流式正文的思考块过滤器：push 收一个分块、返回能马上显示的正文；flush 在流结束时收尾。
// 可能是标签开头的尾巴先压着，等下一个分块再判断。
//
// implicit：这个模型之前出现过孤立的 </think>（模板预填了 <think>），流一开始就当作在思考里，
// 正文先压着不发；等到 </think> 就丢掉前面的思考，一直没等到（这次没思考）就在流结束时把压着的正文一次发出。
// 某次整段流都没有 </think>（这次没思考）时清掉记忆。没有这条记忆时，孤立的 </think> 与它前面的正文已经发出去了：</think> 照常发出，前端据此把它之前的内容隐藏，
// 最终正文（done 与保存的消息）由 SplitThink 剥干净。
type thinkFilter struct {
	in       bool            // 在思考块里
	implicit bool            // 思考块是按记忆默认打开的，不是看到 <think> 打开的
	held     string          // 压着的尾巴（可能是标签的开头）
	withheld strings.Builder // implicit 模式下压着的正文（万一这次没有思考，要原样发出）
	trimLead bool            // 刚出思考块：去掉接下来正文开头的空白
	orphan   bool            // 见过孤立的 </think>
	// implicitMiss：按记忆默认在思考里，结果整段流都没有 </think>（这次没思考）。调用方据此清掉记忆。
	implicitMiss bool
}

func newThinkFilter(implicit bool) *thinkFilter {
	return &thinkFilter{in: implicit, implicit: implicit}
}

func (f *thinkFilter) emit(out *strings.Builder, text string) {
	if f.trimLead {
		text = strings.TrimLeft(text, " \t\r\n")
		if text == "" {
			return
		}
		f.trimLead = false
	}
	out.WriteString(text)
}

// partialTagSuffix 返回 text 末尾可能是某个标签开头的最长部分（不含完整标签）。
func partialTagSuffix(text string, tags ...string) int {
	best := 0
	for _, tag := range tags {
		for n := min(len(tag)-1, len(text)); n > best; n-- {
			if strings.HasSuffix(text, tag[:n]) {
				best = n
				break
			}
		}
	}
	return best
}

func (f *thinkFilter) push(chunk string) string {
	buf := f.held + chunk
	f.held = ""
	var out strings.Builder
	for buf != "" {
		if f.in {
			end := strings.Index(buf, thinkClose)
			if end < 0 {
				keep := partialTagSuffix(buf, thinkClose)
				if f.implicit {
					f.withheld.WriteString(buf[:len(buf)-keep])
				}
				f.held = buf[len(buf)-keep:]
				break
			}
			f.in, f.implicit, f.trimLead = false, false, true
			f.withheld.Reset()
			buf = buf[end+len(thinkClose):]
			continue
		}
		open, end := strings.Index(buf, thinkOpen), strings.Index(buf, thinkClose)
		switch {
		case end >= 0 && (open < 0 || end < open):
			// 孤立的 </think>：前面的正文已经（或正要）发出，</think> 照发，前端据此隐藏它之前的内容。
			f.orphan = true
			f.emit(&out, buf[:end+len(thinkClose)])
			f.trimLead = true
			buf = buf[end+len(thinkClose):]
		case open >= 0:
			f.emit(&out, buf[:open])
			f.in = true
			buf = buf[open+len(thinkOpen):]
		default:
			keep := partialTagSuffix(buf, thinkOpen, thinkClose)
			f.emit(&out, buf[:len(buf)-keep])
			f.held = buf[len(buf)-keep:]
			buf = ""
		}
	}
	return out.String()
}

// flush 在流结束时调用：implicit 模式一直没等到 </think> 时把压着的正文发出；压着的标签尾巴不是标签，照常发出。
// 显式 <think> 没有结尾（输出被截断）时，思考内容不发。
func (f *thinkFilter) flush() string {
	var out strings.Builder
	switch {
	case f.in && f.implicit:
		f.implicitMiss = true
		f.emit(&out, f.withheld.String()+f.held)
	case !f.in:
		f.emit(&out, f.held)
	}
	f.held = ""
	f.withheld.Reset()
	return out.String()
}
