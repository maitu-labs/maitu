import { Fragment, memo, useMemo, type ReactNode } from 'react'
import { parseInline, parseMarkdown, safeHref, type MdBlock, type MdInline } from './markdownModel'

// P10-C1：安全 Markdown 渲染。AST 来自 markdownModel.ts，所有文本都作为 React 子节点输出（自动转义），
// 不使用 dangerouslySetInnerHTML；链接已在解析阶段限定为 http/https，并以新窗口 + noopener noreferrer 打开。

function Inline({ nodes }: { nodes: MdInline[] }) {
  return (
    <>
      {nodes.map((node, i): ReactNode => {
        switch (node.type) {
          case 'text':
            return <Fragment key={i}>{node.text}</Fragment>
          case 'code':
            return <code key={i} className="mono rounded bg-[var(--panel-2)] px-1 py-0.5 text-[0.92em]">{node.text}</code>
          case 'strong':
            return <strong key={i} className="font-semibold text-[var(--ink)]"><Inline nodes={node.children} /></strong>
          case 'link':
            // 解析阶段已用 safeHref 过滤；渲染处再过一次（幂等），让 lint 能在调用点确认外链经过过滤。
            return <a key={i} href={safeHref(node.href)} target="_blank" rel="noopener noreferrer nofollow" className="break-all text-[var(--accent)] underline">{node.text}</a>
        }
      })}
    </>
  )
}

const HEADING_CLASS = ['', 'text-lg', 'text-[13px]', 'text-[13px]', 'text-[13px]', 'text-[13px]', 'text-[13px]']

function Block({ block }: { block: MdBlock }) {
  switch (block.type) {
    case 'heading': {
      const cls = `${HEADING_CLASS[block.level] ?? 'text-sm'} mt-3 mb-1.5 font-semibold text-[var(--ink)] first:mt-0`
      const body = <Inline nodes={block.children} />
      if (block.level <= 2) return <h3 className={cls}>{body}</h3>
      if (block.level === 3) return <h4 className={cls}>{body}</h4>
      return <h5 className={cls}>{body}</h5>
    }
    case 'paragraph':
      return <p className="my-1.5 leading-relaxed">{block.lines.map((line, i) => <span key={i}>{i > 0 && <br />}<Inline nodes={line} /></span>)}</p>
    case 'list': {
      const items = block.items.map((item, i) => <li key={i} className="my-0.5 leading-relaxed"><Inline nodes={item} /></li>)
      return block.ordered
        ? <ol start={block.start} className="my-1.5 list-decimal pl-5">{items}</ol>
        : <ul className="my-1.5 list-disc pl-5">{items}</ul>
    }
    case 'code':
      return <pre className="mono my-2 max-h-80 overflow-auto rounded-lg border border-[var(--line)] bg-[var(--bg-subtle)] p-2.5 text-sm leading-snug whitespace-pre"><code>{block.text}</code></pre>
    case 'table':
      return (
        <div className="my-2 max-w-full overflow-x-auto">
          <table className="w-full border-collapse text-[length:calc(var(--density-font)_-_1px)]">
            <thead>
              <tr>{block.header.map((cell, i) => <th key={i} className="border border-[var(--line)] bg-[var(--panel-2)] px-2 py-[calc(var(--density-row)/10.5)] text-left font-semibold"><Inline nodes={cell} /></th>)}</tr>
            </thead>
            <tbody>
              {block.rows.map((row, r) => (
                <tr key={r}>{block.header.map((_, c) => <td key={c} className="border border-[var(--line)] px-2 py-[calc(var(--density-row)/10.5)] align-top"><Inline nodes={row[c] ?? []} /></td>)}</tr>
              ))}
            </tbody>
          </table>
        </div>
      )
    case 'quote':
      return <blockquote className="my-2 border-l-2 border-[var(--line-strong)] pl-3 text-[var(--ink-2)]">{block.lines.map((line, i) => <div key={i}><Inline nodes={line} /></div>)}</blockquote>
    case 'hr':
      return <hr className="my-3 border-[var(--line)]" />
  }
}

/** 安全渲染 Markdown 文本（AI 回复、诊断报告等）。 */
export const SafeMarkdown = memo(function SafeMarkdown({ text, className = '' }: { text: string; className?: string }) {
  const blocks = useMemo(() => parseMarkdown(text), [text])
  return <div className={`text-[13px] break-words text-[var(--ink-2)] ${className}`}>{blocks.map((block, i) => <Block key={i} block={block} />)}</div>
})

/** v4 P2：安全渲染一段行内 Markdown（AI 解读的结论与要点；粗体、代码、http/https 链接），同样不使用 dangerouslySetInnerHTML。 */
export const SafeInline = memo(function SafeInline({ text }: { text: string }) {
  const nodes = useMemo(() => parseInline(text), [text])
  return <Inline nodes={nodes} />
})
