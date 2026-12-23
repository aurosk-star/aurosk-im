import * as React from "react"

import { ApiError } from "@/lib/api"

interface AsyncState<T> {
  key: string
  data: T | null
  error: string
}

interface UseAsyncDataOptions {
  enabled?: boolean
  keepPreviousData?: boolean
  onSuccess?: () => void
}

/**
 * 基于 key 的异步数据 Hook。
 * 请求状态只在 Promise 回调中更新，避免在 effect 内同步 setState 触发级联渲染。
 */
export function useAsyncData<T>(
  key: string,
  fetcher: () => Promise<T>,
  options: UseAsyncDataOptions = {}
) {
  const { enabled = true, keepPreviousData = false, onSuccess } = options
  const [state, setState] = React.useState<AsyncState<T>>({
    key: "",
    data: null,
    error: "",
  })
  const fetcherRef = React.useRef(fetcher)
  const onSuccessRef = React.useRef(onSuccess)

  React.useEffect(() => {
    fetcherRef.current = fetcher
    onSuccessRef.current = onSuccess
  })

  React.useEffect(() => {
    if (!enabled) return
    let cancelled = false
    fetcherRef.current()
      .then((data) => {
        if (cancelled) return
        setState({ key, data, error: "" })
        onSuccessRef.current?.()
      })
      .catch((err: unknown) => {
        if (cancelled) return
        if (err instanceof ApiError && err.status === 401) return
        setState((prev) => ({
          key,
          data: keepPreviousData ? prev.data : null,
          error: err instanceof Error ? err.message : "加载失败",
        }))
      })
    return () => {
      cancelled = true
    }
  }, [key, enabled, keepPreviousData])

  const isCurrent = state.key === key
  const loading = enabled && !isCurrent
  const data =
    isCurrent || (keepPreviousData && enabled) ? state.data : null
  return {
    data,
    loading,
    error: isCurrent ? state.error : "",
  }
}

export function usePagedQuery<T>(
  key: string,
  fetcher: () => Promise<{ items: T[]; total: number }>,
  options: UseAsyncDataOptions = {}
) {
  const { data, loading, error } = useAsyncData(key, fetcher, {
    ...options,
    keepPreviousData: options.keepPreviousData ?? true,
  })
  return {
    items: data?.items ?? [],
    total: data?.total ?? 0,
    loading,
    error,
  }
}
