import assert from 'node:assert/strict'
import test from 'node:test'
import { marked } from 'marked'
import { renderChatMarkdown, sanitizeChatMarkdown } from './markdown.ts'

test('formats ordinary Markdown, preserving literal code and passive HTTP links', () => {
  const html = renderChatMarkdown([
    '## Heading', '', 'This is **bold** and `inline code`.', '', '- first', '- second', '',
    '```html', '<img src="https://example.test/image.png">', '```', '',
    '[read **more**](https://example.test/?one=1&two=2)',
  ].join('\n'))
  assert.match(html, /<h2>Heading<\/h2>/)
  assert.match(html, /<strong>bold<\/strong>/)
  assert.match(html, /<li>first<\/li>/)
  assert.match(html, /&lt;img src=/)
  assert.match(html, /<a href="https:\/\/example\.test\/\?one=1&amp;two=2" target="_blank" rel="noopener noreferrer">read <strong>more<\/strong><\/a>/)
  assert.doesNotMatch(html, /<img\b/i)
})

test('drops raw HTML and Markdown image sources before a browser can fetch them', () => {
  const html = renderChatMarkdown([
    '<iframe src="https://embed.test/player"></iframe>', '',
    '<video poster="https://image.test/poster"></video>', '',
    'Raw <img src="https://image.test/raw"> and <b>HTML</b>.', '',
    '![preview](https://image.test/remote)', '',
    '![<img src=alt>][tracking]', '', '[tracking]: https://image.test/ref', '',
    '- [x] a task item',
  ].join('\n'))
  assert.doesNotMatch(html, /<(?:iframe|video|img|input|b)\b|https:\/\/(?:image|embed)\.test/i)
  assert.match(html, /preview/)
  assert.match(html, /&lt;img src=alt&gt;/)
  assert.match(html, /\[x\]/)
})

test('invalid, local, credentialed and non-HTTP links display their labels only', () => {
  const html = renderChatMarkdown([
    '[relative](/private)', '[protocol-relative](//example.test)', '[credentials](https://user:placeholder@example.test)',
    '[non-http](data:text/plain,example)', '[custom](example:open)',
  ].join(' '))
  assert.doesNotMatch(html, /<a\b|\bhref=/i)
  assert.match(html, /relative protocol-relative credentials non-http custom/)
})

test('does not change ordinary site Markdown and does not return unsafe HTML when no DOM sanitizer is available', () => {
  const image = '![preview](https://example.test/image.png)'
  assert.match(marked.parse(image), /<img\b/)
  assert.doesNotMatch(renderChatMarkdown(image), /<img\b/)
  assert.equal(sanitizeChatMarkdown('<p>Content</p>'), undefined)
})
