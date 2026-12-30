import { useEffect, useRef, type ReactNode } from 'react'
import type { ApiError, Query } from './api'

// Renders the loading, error and empty states for a query, then the content.
export function Loaded<T>({
  q,
  what,
  isEmpty,
  empty,
  children,
}: {
  q: Query<T>
  what: string
  isEmpty?: (d: T) => boolean
  empty?: ReactNode
  children: (d: T) => ReactNode
}) {
  if (q.error) return <ErrorNote error={q.error} retry={q.reload} what={what} />
  if (!q.data) return <p className="loading" role="status">Loading {what}…</p>
  if (isEmpty?.(q.data)) return <div className="empty">{empty}</div>
  return <>{children(q.data)}</>
}

export function ErrorNote({ error, retry, what }: { error: ApiError; retry?: () => void; what?: string }) {
  return (
    <div className="note bad" role="alert">
      <span>
        {what ? <>Could not load {what}. </> : null}
        {error.message} <span className="mono">({error.code})</span>
      </span>
      {retry && (
        <button className="btn small danger" onClick={retry}>
          Try again
        </button>
      )}
    </div>
  )
}

export function Modal({
  open,
  onClose,
  title,
  children,
  footer,
  onSubmit,
}: {
  open: boolean
  onClose: () => void
  title: string
  children: ReactNode
  footer: ReactNode
  onSubmit: () => void
}) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const d = ref.current
    if (!d) return
    if (open && !d.open) d.showModal()
    if (!open && d.open) d.close()
  }, [open])
  return (
    <dialog ref={ref} onClose={onClose} aria-labelledby="modal-title">
      <form
        onSubmit={(e) => {
          e.preventDefault()
          onSubmit()
        }}
      >
        <header>
          <h2 id="modal-title">{title}</h2>
        </header>
        <div className="body">{children}</div>
        <footer>{footer}</footer>
      </form>
    </dialog>
  )
}

export function StatusTag({ s }: { s: string }) {
  const kind: Record<string, string> = {
    succeeded: 'good',
    matched: 'good',
    pending: 'wait',
    failed: 'bad',
    dead: 'bad',
    missing_in_ledger: 'bad',
    missing_in_report: 'bad',
    amount_mismatch: 'bad',
  }
  return <span className={`tag ${kind[s] ?? 'plain'}`}>{s.replaceAll('_', ' ')}</span>
}
