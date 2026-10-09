/**
 * Read-only rendering of a collaborative document.
 *
 * The document's Y.Doc stores markdown *source* text (agent writes keep the
 * markdown they authored rather than rich nodes — see `src/lib/docMarkdown.ts`),
 * which the TipTap editor shows as raw punctuation. This component
 * re-serializes the fragment to markdown and runs it through the app's
 * markdown renderer, so the same bytes read as formatted content. Mirrors the
 * `.md` branch of `FileViewer` in ObservabilityView; the scroll container is
 * owned by the caller.
 */
import { useEffect, useState } from 'react'
import type * as Y from 'yjs'
import { RichBody } from '@/components/Message'
import { docToMarkdown } from '@/lib/docMarkdown'

export function DocumentReader({ doc, variant }: { doc: Y.Doc; variant: 'full' | 'peek' }) {
  const [text, setText] = useState(() => docToMarkdown(doc))

  useEffect(() => {
    const refresh = () => setText(docToMarkdown(doc))
    doc.on('update', refresh)
    // Covers the first paint *and* the case where the server's initial state
    // landed between render and effect (the fragment can grow after mount).
    refresh()
    return () => { doc.off('update', refresh) }
  }, [doc])

  if (text.trim() === '') {
    return <div className="doc-sheet px-6 py-6 text-[13px] italic text-ink-500">这份文档还没有内容</div>
  }
  return (
    <div
      className={
        variant === 'peek'
          ? 'doc-sheet font-display text-[14px] leading-[1.7] text-ink-900 px-6 py-6'
          : 'doc-sheet font-display text-[15px] leading-[1.75] text-ink-900 px-10 py-8'
      }
      data-testid="doc-reader-body"
    >
      <RichBody body={text} />
    </div>
  )
}
