import { useState } from 'react'
import { Link, useParams } from 'react-router'
import { api, ApiError, useApi } from '../api'
import { formatMoney, formatTime } from '../money'
import type { Account, AccountEntry, List } from '../types'
import { ErrorNote, Loaded, Modal } from '../ui'
import { TransferDialog } from './Transfer'

export function Accounts() {
  const q = useApi<List<Account>>('/v1/accounts')
  const [creating, setCreating] = useState(false)
  const [moving, setMoving] = useState(false)

  return (
    <div className="stack">
      <div className="page-head">
        <div>
          <h1>Accounts</h1>
          <p className="muted">
            Balances are shown in each account's normal direction. Customer wallets are credit-normal (money we owe them); cash and clearing
            accounts are debit-normal (money we hold).
          </p>
        </div>
        <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
          <button className="btn" onClick={() => setMoving(true)} disabled={!q.data || q.data.data.length < 2}>
            Move money
          </button>
          <button className="btn primary" onClick={() => setCreating(true)}>
            Open an account
          </button>
        </div>
      </div>

      <section className="sheet">
        <Loaded
          q={q}
          what="accounts"
          isEmpty={(d) => d.data.length === 0}
          empty={
            <>
              <strong>No accounts yet.</strong>
              <span>Open a credit-normal wallet for a customer, then fund it through a payment.</span>
              <button className="btn primary" onClick={() => setCreating(true)}>
                Open an account
              </button>
            </>
          }
        >
          {(d) => (
            <div className="table-wrap">
              <table>
                <thead>
                  <tr>
                    <th>Account</th>
                    <th>Normal</th>
                    <th>Overdraft</th>
                    <th className="num">Balance</th>
                  </tr>
                </thead>
                <tbody>
                  {d.data.map((a) => (
                    <tr key={a.id}>
                      <td>
                        <Link to={`/accounts/${a.id}`}>{a.name}</Link>
                        <div className="id">{a.id}</div>
                      </td>
                      <td>{a.normal_balance}</td>
                      <td>{a.allow_negative ? 'allowed' : 'blocked'}</td>
                      <td className="num">
                        {formatMoney(a.balance, a.currency)} <span className="muted">{a.currency}</span>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </Loaded>
      </section>

      <CreateAccount open={creating} onClose={() => setCreating(false)} onCreated={q.reload} />
      {q.data && (
        <TransferDialog
          open={moving}
          accounts={q.data.data}
          onClose={() => setMoving(false)}
          onDone={() => {
            setMoving(false)
            q.reload()
          }}
        />
      )}
    </div>
  )
}

function CreateAccount({ open, onClose, onCreated }: { open: boolean; onClose: () => void; onCreated: () => void }) {
  const [name, setName] = useState('')
  const [currency, setCurrency] = useState('IDR')
  const [normal, setNormal] = useState<'credit' | 'debit'>('credit')
  const [allowNegative, setAllowNegative] = useState(false)
  const [error, setError] = useState<ApiError>()
  const [busy, setBusy] = useState(false)

  const close = () => {
    setError(undefined)
    onClose()
  }
  const submit = async () => {
    setBusy(true)
    setError(undefined)
    try {
      await api('/v1/accounts', { body: { name, currency, normal_balance: normal, allow_negative: allowNegative } })
      setName('')
      onCreated()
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
      title="Open an account"
      footer={
        <>
          <button type="button" className="btn" onClick={close}>
            Cancel
          </button>
          <button className="btn primary" disabled={busy || !name}>
            {busy ? 'Opening…' : 'Open account'}
          </button>
        </>
      }
    >
      <label className="field" htmlFor="acct-name">
        Name
        <input id="acct-name" required maxLength={200} value={name} onChange={(e) => setName(e.target.value)} placeholder="Customer wallet: your customer's name" />
      </label>
      <div className="form-grid">
        <label className="field" htmlFor="acct-cur">
          Currency
          <select id="acct-cur" value={currency} onChange={(e) => setCurrency(e.target.value)}>
            <option>IDR</option>
            <option>USD</option>
            <option>SGD</option>
          </select>
        </label>
        <label className="field" htmlFor="acct-normal">
          Normal balance
          <select id="acct-normal" value={normal} onChange={(e) => setNormal(e.target.value as 'credit' | 'debit')}>
            <option value="credit">credit (wallet, liability)</option>
            <option value="debit">debit (cash, asset)</option>
          </select>
        </label>
      </div>
      <label className="check" htmlFor="acct-neg">
        <input id="acct-neg" type="checkbox" checked={allowNegative} onChange={(e) => setAllowNegative(e.target.checked)} />
        Allow the balance to go below zero
      </label>
      {error && <ErrorNote error={error} />}
    </Modal>
  )
}

export function AccountDetail() {
  const { id = '' } = useParams()
  const acct = useApi<Account>(`/v1/accounts/${encodeURIComponent(id)}`)
  const [before, setBefore] = useState('')
  const entries = useApi<List<AccountEntry>>(`/v1/accounts/${encodeURIComponent(id)}/entries?limit=50${before ? `&before=${before}` : ''}`)

  return (
    <div className="stack">
      <p>
        <Link to="/accounts">All accounts</Link>
      </p>
      <Loaded q={acct} what="the account">
        {(a) => (
          <div className="page-head">
            <div>
              <h1>{a.name}</h1>
              <p className="id">{a.id}</p>
            </div>
            <div style={{ textAlign: 'right' }}>
              <div className="muted" style={{ fontSize: 13 }}>
                Balance ({a.normal_balance}-normal)
              </div>
              <span className="total" style={{ fontSize: 22 }}>
                {formatMoney(a.balance, a.currency)} {a.currency}
              </span>
            </div>
          </div>
        )}
      </Loaded>

      <section className="sheet" aria-labelledby="stmt-h">
        <header>
          <h2 id="stmt-h">Statement</h2>
          {before && (
            <button className="btn small" onClick={() => setBefore('')}>
              Back to newest
            </button>
          )}
        </header>
        <Loaded
          q={entries}
          what="entries"
          isEmpty={(d) => d.data.length === 0}
          empty={
            <>
              <strong>No entries on this account.</strong>
              <span>Entries appear here when a transaction touches it.</span>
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
                      <th>Transaction</th>
                      <th className="num">Debit</th>
                      <th className="num">Credit</th>
                      <th className="num">Balance after</th>
                    </tr>
                  </thead>
                  <tbody>
                    {d.data.map((e) => (
                      <tr key={e.id}>
                        <td className="mono" style={{ whiteSpace: 'nowrap' }}>{formatTime(e.created_at)}</td>
                        <td>
                          {e.description || <span className="muted">No description</span>}
                          <div className="id">{e.transaction_id}</div>
                        </td>
                        <td className="num">{e.direction === 'debit' ? formatMoney(e.amount, e.currency) : ''}</td>
                        <td className="num">{e.direction === 'credit' ? formatMoney(e.amount, e.currency) : ''}</td>
                        <td className="num">{formatMoney(e.balance_after, e.currency)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
              {d.next_before && (
                <div className="body">
                  <button className="btn small" onClick={() => setBefore(d.next_before!)}>
                    Older entries
                  </button>
                </div>
              )}
            </>
          )}
        </Loaded>
      </section>
    </div>
  )
}
