import { Link } from 'react-router'
import { useApi } from '../api'
import { formatMoney, formatTime } from '../money'
import type { Delivery, Integrity, List, Payment, ReconRun } from '../types'
import { Loaded } from '../ui'

// The overview answers one question: is the ledger sound, and what needs a person now?
export function Overview() {
  const integrity = useApi<Integrity>('/v1/integrity')
  const dead = useApi<List<Delivery>>('/v1/webhook-deliveries?status=dead&limit=200')
  const payments = useApi<List<Payment>>('/v1/payments?limit=200')
  const runs = useApi<List<ReconRun>>('/v1/reconciliations?limit=1')

  const pending = payments.data?.data.filter((p) => p.status === 'pending').length
  const lastRun = runs.data?.data[0]

  return (
    <div className="stack">
      <div className="page-head">
        <div>
          <h1>Overview</h1>
          <p className="muted">Whether the books balance, and what is waiting for someone.</p>
        </div>
        <button className="btn" onClick={() => [integrity, dead, payments, runs].forEach((q) => q.reload())}>
          Recheck now
        </button>
      </div>

      <section className="sheet" aria-labelledby="integrity-h">
        <Loaded q={integrity} what="the integrity check">
          {(i) => (
            <div className={`verdict ${i.ok ? 'ok' : 'off'}`}>
              <div className="mark" aria-hidden="true">
                {i.ok ? '=' : '≠'}
              </div>
              <div>
                <h2 id="integrity-h">{i.ok ? 'The ledger balances.' : 'The ledger does not balance.'}</h2>
                <p className="muted" style={{ marginTop: 4 }}>
                  {i.ok
                    ? 'Every account balance equals the sum of its entries, and debits equal credits in each currency.'
                    : `${i.drift.length} account balance(s) differ from their entries. Stop posting and investigate.`}{' '}
                  Checked {formatTime(i.checked_at)}.
                </p>
                {i.currencies.length === 0 ? (
                  <p className="muted" style={{ marginTop: 14 }}>
                    Nothing has been posted yet. <Link to="/accounts">Create two accounts</Link> and move money between them.
                  </p>
                ) : (
                  <div className="trial" role="table" aria-label="Trial balance">
                    <div role="row" style={{ display: 'contents' }}>
                      <span role="columnheader" className="muted">Currency</span>
                      <span role="columnheader" className="muted num">Debits</span>
                      <span role="columnheader" className="muted num">Credits</span>
                    </div>
                    {i.currencies.map((c) => (
                      <div role="row" key={c.currency} style={{ display: 'contents' }}>
                        <span role="cell" className="mono">{c.currency}</span>
                        <span role="cell" className="num">
                          <span className={`total${c.debits === c.credits ? '' : ' off'}`}>{formatMoney(c.debits, c.currency)}</span>
                        </span>
                        <span role="cell" className="num">
                          <span className={`total${c.debits === c.credits ? '' : ' off'}`}>{formatMoney(c.credits, c.currency)}</span>
                        </span>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            </div>
          )}
        </Loaded>
      </section>

      <section className="sheet" aria-labelledby="todo-h">
        <header>
          <h2 id="todo-h">Waiting for a person</h2>
        </header>
        <ul className="todo">
          <li>
            <span>
              <span className="count">{dead.data ? dead.data.data.length : '–'}</span> webhook deliveries gave up after every retry
            </span>
            {dead.error ? <span className="tag bad">could not load</span> : <Link to="/webhooks?status=dead">Review dead deliveries</Link>}
          </li>
          <li>
            <span>
              <span className="count">{pending ?? '–'}</span> payments still waiting for the provider
            </span>
            {payments.error ? <span className="tag bad">could not load</span> : <Link to="/payments">Open payments</Link>}
          </li>
          <li>
            <span>
              {lastRun ? (
                <>
                  <span className="count">{lastRun.mismatched}</span> exceptions in the last reconciliation ({formatTime(lastRun.created_at)})
                </>
              ) : runs.data ? (
                'No reconciliation has been run yet.'
              ) : (
                <span className="count">–</span>
              )}
            </span>
            {runs.error ? <span className="tag bad">could not load</span> : <Link to="/reconciliation">Go to reconciliation</Link>}
          </li>
        </ul>
      </section>
    </div>
  )
}
