import { useEffect, useState } from 'react'

export function useSiteContent(getContent: (signal: AbortSignal) => Promise<string>) {
  const [content, setContent] = useState<string>()
  const [error, setError] = useState<string>()

  useEffect(() => {
    const controller = new AbortController()
    getContent(controller.signal).then((body) => {
      if (!controller.signal.aborted) setContent(body ?? '')
    }).catch((cause: unknown) => {
      if (!controller.signal.aborted) setError(cause instanceof Error ? cause.message : '加载失败')
    })
    return () => controller.abort()
  }, [getContent])

  return { content, error }
}
