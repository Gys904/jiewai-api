import DOMPurify from 'dompurify'
import { Marked } from 'marked'

function escapeHtml(text: string) {
  return text.replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;').replaceAll('"', '&quot;')
}

// Do not alter the default marked instance used by the site pages. Suppress raw HTML and
// image URLs before any DOM parsing; the sanitizer adds a second, tag/attribute allowlist.
const chatMarkdown = new Marked({
  renderer: {
    html: () => '',
    image: ({ text }) => escapeHtml(text),
    checkbox: ({ checked }) => checked ? '[x]' : '[ ]',
    link({ href, tokens }) {
      const label = this.parser.parseInline(tokens)
      try {
        const url = new URL(href)
        if ((url.protocol === 'https:' || url.protocol === 'http:') && !url.username && !url.password) {
          return `<a href="${escapeHtml(url.href)}" target="_blank" rel="noopener noreferrer">${label}</a>`
        }
      } catch {
        // Unusable links appear as their label, not as an active element.
      }
      return label
    },
  },
})

export function renderChatMarkdown(content: string) {
  return chatMarkdown.parse(content, { async: false })
}

export function sanitizeChatMarkdown(content: string) {
  if (!DOMPurify.isSupported) return undefined
  try {
    return DOMPurify.sanitize(renderChatMarkdown(content), {
      ALLOWED_TAGS: [
        'p', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'strong', 'em', 'del', 'pre', 'code', 'blockquote',
        'ul', 'ol', 'li', 'br', 'hr', 'a', 'table', 'thead', 'tbody', 'tr', 'th', 'td',
      ],
      ALLOWED_ATTR: ['href', 'target', 'rel', 'start'],
      ADD_URI_SAFE_ATTR: ['target', 'rel', 'start'],
      ALLOW_ARIA_ATTR: false,
      ALLOW_DATA_ATTR: false,
      ALLOWED_URI_REGEXP: /^https?:\/\//i,
    })
  } catch {
    return undefined
  }
}
