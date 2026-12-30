import { useState } from 'react'
import { Link } from 'react-router'
import { api, ApiError, useApi } from '../api'
import { formatMoney, formatTime, parseMoney } from '../money'
import type { Account, List, Payment } from '../types'
import { ErrorNote, Loaded, Modal, StatusTag } from '../ui'

type Outcome = 'ok' | 'failed' | 'lost' | 'short'

const outcomes: Record<Outcome, { label: string; body: (p: Payment) => object }> = {
  ok: { label: 'Settles normally', body: () => ({ outcome: 'succeeded' }) },
  failed: { label: 'Card declined', body: () => ({ outcome: 'failed' }) },
  lost: { label: 'Settles, webhook lost', body: () => ({ outcome: 'succeeded', drop_webhook: true }) },
  short: { label: 'Settles short by 10%', body: (p) => ({ outcome: 'succeeded', settled_amount: Math.max(1, Math.round(p.amount * 0.9)) }) },
}

export function Payments() {
  const [before, setBefore] = useState('')
  const q = useApi<List<Payment>>(`/v1/payments?limit=25${before ? `&before=${before}` : ''}`)
  const accounts = useApi<List<Account>>('/v1/accounts')
  const wallets = accounts.data?.data.filter((a) => !a.id.startsWith('sys_')) ?? []
  const names = new Map(accounts.data?.data.map((a) => [a.id, a.name]))
  const [creating, setCreating] = useState(false)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState<ApiError>()

  const settle = async (p: Payment, o: Outcome) => {
    setBusy(p.id)
    setError(undefined)
    try {
      await api(`/v1/sim/payments/${p.id}/settle`, { body: outcomes[o].body(p) })
      q.reload()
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
          <h1>Payments</h1>
          <p className="muted">
            Incoming payments from the provider. A payment is booked into the ledger only when the provider confirms it. The provider here is a
            simulator, so you can also make it lose a webhook or settle the wrong amount, and then catch that in reconciliation.
          </p>
        </div>
        <button className="btn primary" onClick={() => setCreating(true)} disabled={wallets.length === 0}>
          Collect a payment
        </button>
      </div>
      {accounts.data && wallets.length === 0 && (
        <p className="note info">
          Payments are paid into an account. <Link to="/accounts">Open an account</Link> first.
        </p>
      )}
      {error && <ErrorNote error={error} />}
      <section className="sheet">
        <Loaded
          q={q}
          what="payments"
          isEmpty={(d) => d.data.length === 0}
          empty={
            <>
              <strong>No payments yet.</strong>
              <span>Collect a payment into a wallet, then settle it from this table.</span>
            </>
          }
        >
          {(d) => (
            <>
              <div className="table-wrap">
                <table>
                  <thead>
                    <tr>
                      <th>Created</th>
                      <th>Payment</th>
                      <th>Into</th>
                      <th className="num">Amount</th>
                      <th>Status</th>
                      <th>Provider (simulated)</th>
                    </tr>
                  </thead>
                  <tbody>
                    {d.data.map((p) => (
                      <tr key={p.id}>
                        <td className="mono" style={{ whiteSpace: 'nowrap' }}>{formatTime(p.created_at)}</td>
                        <td>
                          <div className="id">{p.id}</div>
                          <div className="id">ref {p.provider_ref}</div>
                        </td>
                        <td>
                          <Link to={`/accounts/${p.account_id}`}>{names.get(p.account_id) ?? p.account_id}</Link>
                        </td>
                        <td className="num">
                          {formatMoney(p.amount, p.currency)} <span className="muted">{p.currency}</span>
                        </td>
                        <td>
                          <StatusTag s={p.status} /> {p.reconciled_at && <span className="tag plain">reconciled</span>}
                        </td>
                        <td>
                          {p.status === 'pending' ? (
                            <SettleControl disabled={busy === p.id} onSettle={(o) => settle(p, o)} id={p.id} />
                          ) : (
                            <span className="muted" style={{ fontSize: 13 }}>
                              done
                            </span>
                          )}
                        </td>
                      </tr>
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
                    Older payments
                  </button>
                )}
              </div>
            </>
          )}
        </Loaded>
      </section>
      <CollectPayment open={creating} wallets={wallets} onClose={() => setCreating(false)} onDone={q.reload} />
    </div>
  )
}

function SettleControl({ id, disabled, onSettle }: { id: string; disabled: boolean; onSettle: (o: Outcome) => void }) {
  const [o, setO] = useState<Outcome>('ok')
  return (
    <div style={{ display: 'flex', gap: 6 }}>
      <label className="sr-only" htmlFor={`o-${id}`}>
        Simulated provider outcome for {id}
      </label>
      <select id={`o-${id}`} value={o} onChange={(e) => setO(e.target.value as Outcome)} style={{ minHeight: 32, padding: '4px 8px', fontSize: 14, width: 'auto' }}>
        {Object.entries(outcomes).map(([k, v]) => (
          <option key={k} value={k}>
            {v.label}
          </option>
        ))}
      </select>
      <button className="btn small" disabled={disabled} onClick={() => onSettle(o)}>
        {disabled ? 'Sending…' : 'Send'}
      </button>
    </div>
  )
}

function CollectPayment({ open, wallets, onClose, onDone }: { open: boolean; wallets: Account[]; onClose: () => void; onDone: () => void }) {
  const [accountId, setAccountId] = useState('')
  const [amount, setAmount] = useState('')
  const [error, setError] = useState<ApiError>()
  const [busy, setBusy] = useState(false)
  const acct = wallets.find((a) => a.id === accountId)
  const currency = acct?.currency ?? 'IDR'
  const minor = parseMoney(amount, currency)

  const close = () => {
    setError(undefined)
    onClose()
  }
  const submit = async () => {
    if (!acct || minor === null) return
    setBusy(true)
    setError(undefined)
    try {
      await api('/v1/payments', { body: { account_id: accountId, amount: minor } })
      setAmount('')
      onDone()
      close()
    } catch (e) {
      setError(e as ApiError)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal
      open={open}
      onClose={close}
      onSubmit={submit}
      title="Collect a payment"
      footer={
        <>
          <button type="button" className="btn" onClick={close}>
            Cancel
          </button>
          <button className="btn primary" disabled={busy || !acct || minor === null}>
            {busy ? 'Creating…' : 'Create payment'}
          </button>
        </>
      }
    >
      <p className="muted" style={{ fontSize: 14 }}>
        The payment starts as pending. Nothing is booked until the provider confirms it.
      </p>
      <label className="field" htmlFor="pay-acct">
        Pay into
        <select id="pay-acct" required value={accountId} onChange={(e) => setAccountId(e.target.value)}>
          <option value="">Choose an account</option>
          {wallets.map((a) => (
            <option key={a.id} value={a.id}>
              {a.name} ({a.currency})
            </option>
          ))}
        </select>
      </label>
      <label className="field" htmlFor="pay-amount">
        Amount in {currency}
        <input id="pay-amount" className="mono" inputMode="decimal" required value={amount} aria-invalid={amount !== '' && minor === null} onChange={(e) => setAmount(e.target.value)} />
      </label>
      {error && <ErrorNote error={error} />}
    </Modal>
  )
}
