import { useMemo } from 'react'
import DOMPurify from 'dompurify'
import { marked } from 'marked'

export function RichContent({ content, markdown = true }: { content: string; markdown?: boolean }) {
  const html = useMemo(() => DOMPurify.sanitize(markdown ? marked.parse(content, { async: false }) : content, {
    USE_PROFILES: { html: true },
    FORBID_TAGS: ['style', 'iframe', 'form', 'input', 'button', 'textarea', 'select'],
    FORBID_ATTR: ['style'],
  }), [content, markdown])

  return (
    <div
      className='rich-content min-w-0 overflow-x-auto wrap-anywhere leading-relaxed [&_a]:text-accent [&_a]:underline [&_h1]:mb-2 [&_h1]:text-2xl [&_h1]:font-semibold [&_h2]:mb-2 [&_h2]:text-xl [&_h2]:font-semibold [&_h3]:mb-2 [&_h3]:font-semibold [&_img]:h-auto [&_img]:max-w-full [&_li]:ml-5 [&_ol]:list-decimal [&_p:not(:last-child)]:mb-3 [&_pre]:overflow-x-auto [&_pre]:rounded-lg [&_pre]:bg-surface-secondary [&_pre]:p-3 [&_ul]:list-disc'
      dangerouslySetInnerHTML={{ __html: html }}
    />
  )
}
