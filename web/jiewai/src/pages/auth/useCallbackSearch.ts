import { useEffect, useState } from 'react'
import { useLocation, useNavigate } from 'react-router'

export function useCallbackSearch() {
  const { pathname, search } = useLocation()
  const navigate = useNavigate()
  const [entrySearch] = useState(search)

  // 回调参数仅保留在当前组件中，避免继续出现在地址栏和后续请求来源里。
  useEffect(() => {
    if (search) void navigate(pathname, { replace: true })
  }, [navigate, pathname, search])

  return { entrySearch, cleaning: Boolean(search) }
}
