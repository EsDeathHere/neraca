import { Fragment, useState } from 'react'
import { Link } from 'react-router'
import { api, ApiError, useApi } from '../api'
import { formatMoney, formatTime } from '../money'
import type { Account, List, Transaction } from '../types'
import { ErrorNote, Loaded } from '../ui'

export function Transactions() {
  const [before, setBefore] = useState('')
  const q = useApi<List<Transaction>>(`/v1/transactions?limit=25${before ? `&before=${before}` : ''}`)
  const accounts = useApi<List<Account>>('/v1/accounts')
  const names = new Map(accounts.data?.data.map((a) => [a.id, a.name]))
  const [reversing, setReversing] = useState('')
  const [error, setError] = useState<ApiError>()

  const reverse = async (t: Transaction) => {
    if (!window.confirm(`Post a reversal of ${t.id}? Every entry will be booked again in the opposite direction.`)) return
    setReversing(t.id)
    setError(undefined)
    try {
      await api(`/v1/transactions/${t.id}/reverse`, { method: 'POST' })
      q.reload()
    } catch (e) {
      setError(e as ApiError)
    } finally {
      setReversing('')
    }
  }

  return (
    <div className="stack">
      <div className="page-head">
        <div>
          <h1>Transactions</h1>
          <p className="muted">The journal, newest first. Nothing here can be edited or deleted; a mistake is corrected by posting its reversal.</p>
        </div>
      </div>
      {error && <ErrorNote error={error} />}
      <section className="sheet">
        <Loaded
          q={q}
          what="transactions"
          isEmpty={(d) => d.data.length === 0}
          empty={
            <>
              <strong>The journal is empty.</strong>
              <span>
                Transactions appear when a payment settles or money moves between <Link to="/accounts">accounts</Link>.
              </span>
            </>
          }
        >
          {(d) => (
            <>
              <div className="table-wrap">
                <table>
                  <thead>
                    <tr>
                      <th>When</th>
                      <th>Transaction / account</th>
                      <th className="num">Debit</th>
                      <th className="num">Credit</th>
                      <th>
                        <span className="sr-only">Actions</span>
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {d.data.map((t) => (
                      <Fragment key={t.id}>
                        <tr>
                          <td className="mono" style={{ whiteSpace: 'nowrap' }}>{formatTime(t.created_at)}</td>
                          <td>
                            <strong style={{ fontWeight: 500 }}>{t.description || 'No description'}</strong>{' '}
                            {t.reversal_of && <span className="tag plain">reversal of {t.reversal_of}</span>}
                            {t.reversed_by && <span className="tag plain">reversed</span>}
                            <div className="id">{t.id}</div>
                          </td>
                          <td />
                          <td />
                          <td style={{ textAlign: 'right' }}>
                            {!t.reversal_of && !t.reversed_by && (
                              <button className="btn small" disabled={reversing === t.id} onClick={() => reverse(t)}>
                                {reversing === t.id ? 'Reversing…' : 'Reverse'}
                              </button>
                            )}
                          </td>
                        </tr>
                        {t.entries.map((e) => (
                          <tr key={e.id} className="sub">
                            <td />
                            <td style={{ paddingLeft: e.direction === 'credit' ? 40 : 16 }}>
                              <Link to={`/accounts/${e.account_id}`}>{names.get(e.account_id) ?? e.account_id}</Link>
                            </td>
                            <td className="num">{e.direction === 'debit' ? `${formatMoney(e.amount, e.currency)} ${e.currency}` : ''}</td>
                            <td className="num">{e.direction === 'credit' ? `${formatMoney(e.amount, e.currency)} ${e.currency}` : ''}</td>
                            <td />
                          </tr>
                        ))}
                      </Fragment>
                    ))}
                  </tbody>
                </table>
              </div>
              <div className="body" style={{ display: 'flex', gap: 8 }}>
                {before && (
                  <button className="btn small" onClick={() => setBefore('')}>
                    Back to newest
                  </button>
                )}
                {d.next_before && (
                  <button className="btn small" onClick={() => setBefore(d.next_before!)}>
                    Older transactions
                  </button>
                )}
              </div>
            </>
          )}
        </Loaded>
      </section>
    </div>
  )
}
