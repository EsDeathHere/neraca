import { useState } from 'react'
import { Link } from 'react-router'
import { api, ApiError, useApi } from '../api'
import { formatMoney, formatTime } from '../money'
import type { List, ReconItem, ReconRun } from '../types'
import { ErrorNote, Loaded, StatusTag } from '../ui'

const explain: Record<ReconItem['kind'], string> = {
  matched: 'Booked for the same amount the provider settled.',
  missing_in_ledger: 'The provider settled it but the ledger never booked it. Usually a lost webhook.',
  amount_mismatch: 'Booked, but for a different amount than the provider settled.',
  missing_in_report: 'Booked in the ledger, but the provider has not settled it.',
}

export function Reconciliation() {
  const runs = useApi<List<ReconRun>>('/v1/reconciliations?limit=20')
  const [selected, setSelected] = useState('')
  const runId = selected || runs.data?.data[0]?.id || ''
  const run = useApi<ReconRun>(runId ? `/v1/reconciliations/${runId}` : null)
  const [csv, setCsv] = useState('')
  const [busy, setBusy] = useState('')
  const [error, setError] = useState<ApiError>()

  const fetchReport = async () => {
    setBusy('fetch')
    setError(undefined)
    try {
      setCsv(await api<string>('/v1/sim/settlement-report'))
    } catch (e) {
      setError(e as ApiError)
    } finally {
      setBusy('')
    }
  }
  const reconcile = async () => {
    setBusy('run')
    setError(undefined)
    try {
      const r = await api<ReconRun>('/v1/reconciliations', { csv })
      setSelected(r.id)
      runs.reload()
    } catch (e) {
      setError(e as ApiError)
    } finally {
      setBusy('')
    }
  }
  const resolve = async (it: ReconItem) => {
    setBusy(`item-${it.id}`)
    setError(undefined)
    try {
      await api(`/v1/reconciliation-items/${it.id}/resolve`, { method: 'POST' })
      run.reload()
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
          <h1>Reconciliation</h1>
          <p className="muted">
            Compare the provider's settlement report with the ledger. Every payment the provider settled must be booked for the same amount, and
            every booked payment must appear in a report.
          </p>
        </div>
      </div>

      <div className="split">
        <section className="sheet" aria-labelledby="result-h">
          <header>
            <h2 id="result-h">{run.data ? `Run ${formatTime(run.data.created_at)}` : 'Result'}</h2>
            {run.data && (
              <span className="muted" style={{ fontSize: 14 }}>
                {run.data.rows} report rows, {run.data.matched} matched, <strong style={{ color: run.data.mismatched ? 'var(--red)' : undefined }}>{run.data.mismatched} exceptions</strong>
              </span>
            )}
          </header>
          {!runId && runs.data ? (
            <div className="empty">
              <strong>No reconciliation has been run.</strong>
              <span>Fetch the provider's report on the right, then run it against the ledger.</span>
            </div>
          ) : runs.error ? (
            <div className="body">
              <ErrorNote error={runs.error} retry={runs.reload} what="reconciliation runs" />
            </div>
          ) : (
            <Loaded q={run} what="the run">
              {(r) =>
                r.items!.length === 0 ? (
                  <div className="empty">
                    <strong>The report had no settled payments and nothing is waiting in the ledger.</strong>
                  </div>
                ) : (
                  <div className="table-wrap">
                    <table>
                      <thead>
                        <tr>
                          <th>Finding</th>
                          <th>Payment</th>
                          <th className="num">Provider</th>
                          <th className="num">Ledger</th>
                          <th>
                            <span className="sr-only">Action</span>
                          </th>
                        </tr>
                      </thead>
                      <tbody>
                        {r.items!.map((it) => (
                          <tr key={it.id}>
                            <td style={{ maxWidth: 280 }}>
                              <StatusTag s={it.kind} />
                              {it.kind !== 'matched' && (
                                <div className="muted" style={{ fontSize: 13, marginTop: 4 }}>
                                  {explain[it.kind]}
                                </div>
                              )}
                            </td>
                            <td>
                              <div className="id">{it.payment_id ?? 'unknown payment'}</div>
                              <div className="id">ref {it.provider_ref}</div>
                            </td>
                            <td className="num">{it.report_amount != null ? formatMoney(it.report_amount, it.currency) : '–'}</td>
                            <td className="num">{it.ledger_amount != null ? formatMoney(it.ledger_amount, it.currency) : '–'}</td>
                            <td style={{ textAlign: 'right' }}>
                              {it.kind === 'matched' ? null : it.resolved_at ? (
                                <span className="tag good">resolved</span>
                              ) : (
                                <button className="btn small" disabled={busy === `item-${it.id}`} onClick={() => resolve(it)}>
                                  {it.kind === 'missing_in_ledger' && it.payment_id ? 'Book it now' : 'Mark resolved'}
                                </button>
                              )}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                )
              }
            </Loaded>
          )}
        </section>

        <div className="stack">
          <section className="sheet" aria-labelledby="report-h">
            <header>
              <h2 id="report-h">Settlement report</h2>
            </header>
            <div className="body stack" style={{ gap: 12 }}>
              <button className="btn" onClick={fetchReport} disabled={busy !== ''}>
                {busy === 'fetch' ? 'Fetching…' : "Fetch the simulator's report"}
              </button>
              <label className="field" htmlFor="csv">
                CSV
                <span className="hint">provider_ref,amount,currency,status. Paste a real report here instead if you have one.</span>
                <textarea id="csv" value={csv} onChange={(e) => setCsv(e.target.value)} spellCheck={false} />
              </label>
              <button className="btn primary" onClick={reconcile} disabled={busy !== '' || csv.trim() === ''}>
                {busy === 'run' ? 'Reconciling…' : 'Reconcile against the ledger'}
              </button>
              {error && <ErrorNote error={error} />}
            </div>
          </section>

          <section className="sheet" aria-labelledby="runs-h">
            <header>
              <h2 id="runs-h">Earlier runs</h2>
            </header>
            <Loaded q={runs} what="runs" isEmpty={(d) => d.data.length === 0} empty={<span>Runs you make are listed here.</span>}>
              {(d) => (
                <ul className="todo">
                  {d.data.map((r) => (
                    <li key={r.id}>
                      <button className="btn link" aria-current={r.id === runId ? 'true' : undefined} onClick={() => setSelected(r.id)}>
                        {formatTime(r.created_at)}
                      </button>
                      <span className={r.mismatched ? 'tag bad' : 'tag good'}>{r.mismatched ? `${r.mismatched} exceptions` : 'all matched'}</span>
                    </li>
                  ))}
                </ul>
              )}
            </Loaded>
          </section>
          <p className="muted" style={{ fontSize: 14 }}>
            Need data to reconcile? Settle a few <Link to="/payments">payments</Link> with different simulated outcomes first.
          </p>
        </div>
      </div>
    </div>
  )
}
