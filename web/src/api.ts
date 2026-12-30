import { useCallback, useEffect, useState } from 'react'

const KEY = 'neraca.apiKey'

export const getKey = () => sessionStorage.getItem(KEY) ?? ''
export const setKey = (k: string) => sessionStorage.setItem(KEY, k)
export const clearKey = () => sessionStorage.removeItem(KEY)

export class ApiError extends Error {
  constructor(
    public status: number,
    public code: string,
    message: string,
  ) {
    super(message)
  }
}

type Opts = { method?: string; body?: unknown; csv?: string; key?: string }

// Every write carries a fresh Idempotency-Key, so a request retried by the
// browser or a double click is applied once.
export async function api<T>(path: string, opts: Opts = {}): Promise<T> {
  const method = opts.method ?? (opts.body !== undefined || opts.csv !== undefined ? 'POST' : 'GET')
  const headers: Record<string, string> = { Authorization: `Bearer ${opts.key ?? getKey()}` }
  let body: string | undefined
  if (opts.csv !== undefined) {
    headers['Content-Type'] = 'text/csv'
    body = opts.csv
  } else if (opts.body !== undefined) {
    headers['Content-Type'] = 'application/json'
    body = JSON.stringify(opts.body)
  }
  if (method !== 'GET') headers['Idempotency-Key'] = crypto.randomUUID()

  let res: Response
  try {
    res = await fetch(path, { method, headers, body })
  } catch {
    throw new ApiError(0, 'network', 'Could not reach the Neraca API. Check that the server is running.')
  }
  if (res.status === 401 && !opts.key) window.dispatchEvent(new Event('neraca:unauthorized'))
  const text = await res.text()
  if (!res.ok) {
    let code = 'http_' + res.status
    let message = `The server answered ${res.status}.`
    try {
      const e = JSON.parse(text).error
      code = e.code
      message = e.message
    } catch {
      /* not a JSON error body */
    }
    throw new ApiError(res.status, code, message)
  }
  if (res.headers.get('Content-Type')?.includes('text/csv')) return text as T
  return JSON.parse(text) as T
}

export type Query<T> = {
  data?: T
  error?: ApiError
  loading: boolean
  reload: () => void
}

export function useApi<T>(path: string | null): Query<T> {
  const [state, setState] = useState<{ data?: T; error?: ApiError; loading: boolean }>({ loading: true })
  const [tick, setTick] = useState(0)
  useEffect(() => {
    if (!path) return
    let live = true
    setState((s) => ({ ...s, loading: true }))
    api<T>(path).then(
      (data) => live && setState({ data, loading: false }),
      (error: ApiError) => live && setState({ error, loading: false }),
    )
    return () => {
      live = false
    }
  }, [path, tick])
  const reload = useCallback(() => setTick((t) => t + 1), [])
  return { ...state, reload }
}
