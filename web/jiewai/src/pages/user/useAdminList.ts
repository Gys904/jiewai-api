import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

export const ADMIN_PAGE_SIZE = 10

export interface AdminListQuery<Order> {
  keyword: string
  page: number
  pageSize: number
  order: Order
}

interface AdminListState<Row, Order> {
  query: AdminListQuery<Order>
  result?: { rows: Row[]; error?: Error }
  searchPage: number
  searchQuery?: AdminListQuery<Order>
  lastListPage?: number
  loadingAction?: 'refresh'
}

export function useAdminList<Row, Order>(
  loadRows: (query: AdminListQuery<Order>, signal: AbortSignal) => Promise<Row[] | null>,
  initialOrder: Order,
  loadError: string,
) {
  const { t } = useTranslation()
  const [list, setList] = useState<AdminListState<Row, Order>>({
    query: { keyword: '', page: 0, pageSize: ADMIN_PAGE_SIZE, order: initialOrder },
    searchPage: 0,
  })
  const { query, result, searchPage, searchQuery, lastListPage, loadingAction } = list
  const { keyword, page: listPage, pageSize, order } = query
  const requestQuery = searchQuery ?? query

  useEffect(() => {
    const controller = new AbortController()
    loadRows(requestQuery, controller.signal).then((data) => {
      if (controller.signal.aborted) return
      const rows = data ?? []
      setList((current) => {
        if ((current.searchQuery ?? current.query) !== requestQuery) return current
        if (requestQuery.keyword) {
          const last = Math.max(0, Math.ceil(rows.length / current.query.pageSize) - 1)
          return { ...current, result: { rows }, searchPage: Math.min(current.searchPage, last), loadingAction: undefined }
        }
        // 列表没有总数。满页之后的下一页可能为空，此时回到前一页。
        if (rows.length === 0 && requestQuery.page > 0) {
          const previousPage = requestQuery.page - 1
          return { ...current, query: { ...requestQuery, page: previousPage }, lastListPage: previousPage }
        }
        return {
          ...current,
          result: { rows },
          lastListPage: rows.length < requestQuery.pageSize ? requestQuery.page : current.lastListPage,
          loadingAction: undefined,
        }
      })
    }).catch((error: unknown) => {
      if (controller.signal.aborted) return
      setList((current) => (current.searchQuery ?? current.query) === requestQuery
        ? { ...current, result: { rows: [], error: error instanceof Error ? error : new Error() }, loadingAction: undefined }
        : current)
    })
    return () => controller.abort()
  }, [loadRows, requestQuery])

  const rows = result?.rows ?? []
  const page = keyword ? searchPage : listPage
  const lastPage = keyword ? Math.max(0, Math.ceil(rows.length / pageSize) - 1) : lastListPage
  const maxPage = lastPage ?? page + (rows.length === pageSize ? 1 : 0)

  const search = (nextKeyword: string) => setList((current) => ({
    query: { ...current.query, keyword: nextKeyword, page: 0 },
    searchPage: 0,
  }))

  const changeOrder = (nextOrder: Order) => setList((current) => ({
    query: { ...current.query, order: nextOrder, page: 0 },
    searchPage: 0,
  }))

  const changePageSize = (nextPageSize: number) => setList((current) => {
    if (nextPageSize === current.query.pageSize) return current
    const query = { ...current.query, page: 0, pageSize: nextPageSize }
    if (!query.keyword) return { query, searchPage: 0 }
    // 搜索接口返回全部结果，调整每页条数时继续使用当前搜索请求。
    return { ...current, query, searchPage: 0, searchQuery: current.searchQuery ?? current.query }
  })

  const goToPage = (nextPage: number) => {
    if (nextPage < 0 || nextPage > maxPage || nextPage === page) return
    setList((current) => current.query.keyword
      ? { ...current, searchPage: nextPage }
      : { ...current, query: { ...current.query, page: nextPage }, result: undefined })
  }

  const refresh = () => setList((current) => ({
    query: { ...current.query },
    searchPage: current.searchPage,
    loadingAction: 'refresh',
  }))

  const updateRows = (update: (row: Row) => Row) => setList((current) => {
    if (!current.result || current.result.error) return current
    return { ...current, result: { rows: current.result.rows.map(update) } }
  })

  return {
    rows, keyword, order, page, pageSize, maxPage, lastPage, loadingAction,
    isLoading: !result, error: result?.error && (result.error.message || t(loadError)),
    search, changeOrder, changePageSize, goToPage, refresh, updateRows,
  }
}
