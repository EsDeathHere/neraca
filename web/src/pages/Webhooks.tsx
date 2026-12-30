import { useState } from 'react'
import { useSearchParams } from 'react-router'
import { api, ApiError, useApi } from '../api'
import { formatTime } from '../money'
import type { Delivery, Endpoint, List } from '../types'
import { ErrorNote, Loaded, StatusTag } from '../ui'

const filters = ['', 'pending', 'succeeded', 'dead'] as const

export function Webhooks() {
  const [params, setParams] = useSearchParams()
  const status = (params.get('status') ?? '') as (typeof filters)[number]
  const endpoints = useApi<List<Endpoint>>('/v1/webhook-endpoints')
  const deliveries = useApi<List<Delivery>>(`/v1/webhook-deliveries?limit=50${status ? `&status=${status}` : ''}`)
  const [url, setUrl] = useState('')
  const [created, setCreated] = useState<Endpoint>()
  const [busy, setBusy] = useState('')
  const [error, setError] = useState<ApiError>()

  const addEndpoint = async () => {
    setBusy('add')
    setError(undefined)
    try {
      setCreated(await api<Endpoint>('/v1/webhook-endpoints', { body: { url } }))
      setUrl('')
      endpoints.reload()
    } catch (e) {
      setError(e as ApiError)
    } finally {
      setBusy('')
    }
  }
  const retry = async (d: Delivery) => {
    setBusy(`d-${d.id}`)
    setError(undefined)
    try {
      await api(`/v1/webhook-deliveries/${d.id}/retry`, { method: 'POST' })
      deliveries.reload()
    } catch (e) {
      setError(e as ApiError)
    } finally {
      setBusy('')
    }
  }

  return (
    <div className="stack">
      <div className="page-head">
        <div>
          <h1>Webhooks</h1>
          <p className="muted">
            Every ledger event is written to an outbox in the same database transaction, then delivered with an HMAC signature. Failed deliveries
            are retried with exponential backoff for up to 8 attempts, then marked dead.
          </p>
        </div>
      </div>

      <div className="split">
        <section className="sheet" aria-labelledby="del-h">
          <header>
            <h2 id="del-h">Deliveries</h2>
            <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }} role="group" aria-label="Filter by status">
              {filters.map((f) => (
                <button
                  key={f || 'all'}
                  className="btn small"
                  aria-pressed={status === f}
                  style={status === f ? { background: 'var(--ink)', color: 'var(--sheet)' } : undefined}
                  onClick={() => setParams(f ? { status: f } : {})}
                >
                  {f || 'all'}
                </button>
              ))}
            </div>
          </header>
          <Loaded
            q={deliveries}
            what="deliveries"
            isEmpty={(d) => d.data.length === 0}
            empty={
              status ? (
                <span>No {status} deliveries.</span>
              ) : (
                <>
                  <strong>Nothing has been delivered yet.</strong>
                  <span>Add an endpoint, then post a transaction or settle a payment. Events created before an endpoint existed are not sent to it.</span>
                </>
              )
            }
          >
            {(d) => (
              <div className="table-wrap">
                <table>
                  <thead>
                    <tr>
                      <th>Event</th>
                      <th>Status</th>
                      <th className="num">Attempts</th>
                      <th>Last result</th>
                      <th>
                        <span className="sr-only">Action</span>
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {d.data.map((x) => (
                      <tr key={x.id}>
                        <td>
                          <span className="mono" style={{ fontSize: 13 }}>{x.event_type}</span>
                          <div className="id">{x.endpoint_url}</div>
                        </td>
                        <td>
                          <StatusTag s={x.status} />
                          {x.status === 'pending' && x.attempts > 0 && (
                            <div className="muted" style={{ fontSize: 13 }}>
                              next {formatTime(x.next_attempt_at)}
                            </div>
                          )}
                        </td>
                        <td className="num">{x.attempts}</td>
                        <td style={{ maxWidth: 260, fontSize: 13 }}>
                          {x.last_status_code && <span className="mono">HTTP {x.last_status_code} </span>}
                          {x.last_error ? <span className="muted">{x.last_error}</span> : x.status === 'succeeded' ? null : <span className="muted">not tried yet</span>}
                        </td>
                        <td style={{ textAlign: 'right' }}>
                          {x.status !== 'succeeded' && (
                            <button className="btn small" disabled={busy === `d-${x.id}`} onClick={() => retry(x)}>
                              Retry now
                            </button>
                          )}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </Loaded>
        </section>

        <div className="stack">
          <section className="sheet" aria-labelledby="ep-h">
            <header>
              <h2 id="ep-h">Endpoints</h2>
            </header>
            <form
              className="body stack"
              style={{ gap: 12 }}
              onSubmit={(e) => {
                e.preventDefault()
                addEndpoint()
              }}
            >
              <label className="field" htmlFor="ep-url">
                Endpoint URL
                <input id="ep-url" className="mono" type="url" required placeholder="https://your-service.example/webhooks" value={url} onChange={(e) => setUrl(e.target.value)} />
              </label>
              <button className="btn primary" disabled={busy === 'add' || !url}>
                {busy === 'add' ? 'Adding…' : 'Add endpoint'}
              </button>
              {error && <ErrorNote error={error} />}
              {created && (
                <div className="note good" role="status" style={{ display: 'grid' }}>
                  <span>Signing secret for {created.url}. It is shown once; store it now.</span>
                  <code className="secret">{created.secret}</code>
                </div>
              )}
            </form>
            <Loaded q={endpoints} what="endpoints" isEmpty={(d) => d.data.length === 0} empty={<span>No endpoints. Events are recorded but not sent anywhere.</span>}>
              {(d) => (
                <ul className="todo" style={{ borderTop: '1px solid var(--rule)' }}>
                  {d.data.map((ep) => (
                    <li key={ep.id}>
                      <span className="id" style={{ color: 'var(--ink)' }}>{ep.url}</span>
                    </li>
                  ))}
                </ul>
              )}
            </Loaded>
          </section>
        </div>
      </div>
    </div>
  )
}
