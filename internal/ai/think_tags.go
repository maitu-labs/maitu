package ai

import "strings"

// 正文里夹带的思考块（v6 尾项）。
//
// 部分自部署模型（vLLM / SGLang / Ollama 没开推理解析时的 Qwen3、DeepSeek-R1 蒸馏版、MiniMax 等）把思考过程写进
// content 开头，用 <think>…</think> 包起来；还有一类模型的对话模板已经在提示末尾预填了 <think>，输出里只有结尾的
// </think>。这些思考内容不显示给用户：非流式按整段剥掉（SplitThink），流式用 thinkFilter 边收边剥，
// 标签被拆在两个分块之间也能认出。剥下来的思考只存进会话历史，回不回传按服务商规则。

const (
	thinkOpen  = "<think>"
	thinkClose = "</think>"
)

// 只认模型输出格式里的思考块，正文里正常提到这两个标签（例如回答“<think> 标签是什么意思”）不剥：
//   - 开头的思考块：正文（去掉开头空白后）以 <think> 开头，到第一个 </think> 为止；没有 </think> 的（输出被截断）整段算思考。
//   - 模板预填了 <think>、正文里只有结尾标签：第一个 </think> 前面没有 <think>、紧挨着的前一个字符不是反引号、
//     后面紧跟换行或就是正文结尾（模型的输出格式是 “…思考\n</think>\n\n回答”），它之前的全部算思考。
const thinkSpace = " \t\r\n"

// SplitThink 把正文开头的思考块剥出来，返回去掉思考后的正文（去掉开头空白）与思考内容。不是思考块时原样返回。
func SplitThink(content string) (visible, thought string) {
	visible, thought, _ = splitThink(content)
	return visible, thought
}

// splitThink 同 SplitThink；orphan 报告是不是“模板预填 <think>、只有结尾标签”的格式。
func splitThink(content string) (visible, thought string, orphan bool) {
	body := strings.TrimLeft(content, thinkSpace)
	if strings.HasPrefix(body, thinkOpen) {
		rest := body[len(thinkOpen):]
		end := strings.Index(rest, thinkClose)
		if end < 0 {
			return "", strings.TrimSpace(rest), false // 没有结尾：被截断的思考
		}
		return strings.TrimLeft(rest[end+len(thinkClose):], thinkSpace), strings.TrimSpace(rest[:end]), false
	}
	if end := orphanThinkClose(content); end >= 0 {
		return strings.TrimLeft(content[end+len(thinkClose):], thinkSpace), strings.TrimSpace(content[:end]), true
	}
	return content, "", false
}

// orphanThinkClose 返回符合“模板预填 <think>”输出格式的孤立 </think> 的位置，不符合时为 -1。
func orphanThinkClose(content string) int {
	end := strings.Index(content, thinkClose)
	if end < 0 || strings.Contains(content[:end], thinkOpen) || (end > 0 && content[end-1] == '`') {
		return -1
	}
	if after := content[end+len(thinkClose):]; after != "" && after[0] != '\n' && after[0] != '\r' {
		return -1
	}
	return end
}

// hasThinkTag 报告正文里是否夹带思考块（部分自部署模型把思考写进 content）。
func hasThinkTag(content string) bool {
	return strings.Contains(content, thinkOpen) || strings.Contains(content, thinkClose)
}

// thinkFilter 是流式正文的思考块过滤器：push 收一个分块、返回能马上显示的正文；flush 在流结束时收尾。
// 只在流开头认 <think>（前面只有空白）：开头可能是标签的半截先压着，等下一个分块再判断；一旦出现别的正文，
// 之后原样放行（正文里提到标签不剥）。孤立的 </think> 不在这里认：它与之前的正文原样发出，前端按同样的格式规则隐藏，
// 最终正文（done 与保存的消息）由 SplitThink 剥干净，调用方据此记住模型（见 chatTurnOnce）。
//
// implicit：这个模型之前出现过符合格式的孤立 </think>（模板预填了 <think>），流一开始就当作在思考里，
// 正文先压着不发；等到 </think> 就丢掉前面的思考，一直没等到（这次没思考）就在流结束时把压着的正文一次发出，并清掉记忆。
type thinkFilter struct {
	in       bool            // 在思考块里
	implicit bool            // 思考块是按记忆默认打开的，不是看到 <think> 打开的
	pass     bool            // 已经过了开头：之后原样放行
	held     string          // 压着的内容（开头的空白与可能是标签的半截，或思考块里可能是结尾标签的半截）
	withheld strings.Builder // implicit 模式下压着的正文（万一这次没有思考，要原样发出）
	trimLead bool            // 刚出思考块：去掉接下来正文开头的空白
	// implicitMiss：按记忆默认在思考里，结果整段流都没有 </think>（这次没思考）。调用方据此清掉记忆。
	implicitMiss bool
}

func newThinkFilter(implicit bool) *thinkFilter {
	return &thinkFilter{in: implicit, implicit: implicit}
}

func (f *thinkFilter) emit(out *strings.Builder, text string) {
	if f.trimLead {
		text = strings.TrimLeft(text, thinkSpace)
		if text == "" {
			return
		}
		f.trimLead = false
	}
	out.WriteString(text)
}

// partialTagSuffix 返回 text 末尾可能是 tag 开头的最长部分（不含完整标签）。
func partialTagSuffix(text, tag string) int {
	for n := min(len(tag)-1, len(text)); n > 0; n-- {
		if strings.HasSuffix(text, tag[:n]) {
			return n
		}
	}
	return 0
}

func (f *thinkFilter) push(chunk string) string {
	var out strings.Builder
	if f.pass {
		f.emit(&out, chunk)
		return out.String()
	}
	buf := f.held + chunk
	f.held = ""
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
			// 思考块结束：之后的都是正文，原样放行。
			f.in, f.implicit, f.trimLead, f.pass = false, false, true, true
			f.withheld.Reset()
			f.emit(&out, buf[end+len(thinkClose):])
			break
		}
		body := strings.TrimLeft(buf, thinkSpace)
		switch {
		case strings.HasPrefix(body, thinkOpen):
			f.in = true
			buf = body[len(thinkOpen):]
		case strings.HasPrefix(thinkOpen, body):
			f.held = buf // 只有空白或 <think> 的半截：再等一块
			buf = ""
		default:
			f.pass = true
			f.emit(&out, buf)
			buf = ""
		}
	}
	return out.String()
}

// flush 在流结束时调用：implicit 模式一直没等到 </think> 时把压着的正文发出；开头压着的不是标签，照常发出。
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
