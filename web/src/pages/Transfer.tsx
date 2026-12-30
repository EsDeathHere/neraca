import { useState } from 'react'
import { api, ApiError } from '../api'
import { formatMoney, parseMoney } from '../money'
import type { Account } from '../types'
import { ErrorNote, Modal } from '../ui'

export function TransferDialog({
  open,
  accounts,
  onClose,
  onDone,
}: {
  open: boolean
  accounts: Account[]
  onClose: () => void
  onDone: () => void
}) {
  const [from, setFrom] = useState('')
  const [to, setTo] = useState('')
  const [amount, setAmount] = useState('')
  const [description, setDescription] = useState('')
  const [error, setError] = useState<ApiError>()
  const [busy, setBusy] = useState(false)

  const src = accounts.find((a) => a.id === from)
  const dst = accounts.find((a) => a.id === to)
  const currency = src?.currency ?? 'IDR'
  const minor = parseMoney(amount, currency)
  const sameCurrency = !src || !dst || src.currency === dst.currency
  const valid = src && dst && from !== to && minor !== null && sameCurrency

  const close = () => {
    setError(undefined)
    onClose()
  }
  const submit = async () => {
    if (!valid) return
    setBusy(true)
    setError(undefined)
    try {
      await api('/v1/transfers', { body: { from, to, amount: minor, description } })
      setAmount('')
      setDescription('')
      onDone()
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
      title="Move money between accounts"
      footer={
        <>
          <button type="button" className="btn" onClick={close}>
            Cancel
          </button>
          <button className="btn primary" disabled={busy || !valid}>
            {busy ? 'Posting…' : minor && src ? `Post ${formatMoney(minor, currency)} ${currency}` : 'Post transfer'}
          </button>
        </>
      }
    >
      <p className="muted" style={{ fontSize: 14 }}>
        Posts one balanced transaction: a debit on the source and a credit on the destination. A wallet without overdraft cannot go below zero.
      </p>
      <label className="field" htmlFor="tr-from">
        From
        <select id="tr-from" required value={from} onChange={(e) => setFrom(e.target.value)}>
          <option value="">Choose the source account</option>
          {accounts.map((a) => (
            <option key={a.id} value={a.id}>
              {a.name} ({formatMoney(a.balance, a.currency)} {a.currency})
            </option>
          ))}
        </select>
      </label>
      <label className="field" htmlFor="tr-to">
        To
        <select id="tr-to" required value={to} onChange={(e) => setTo(e.target.value)}>
          <option value="">Choose the destination account</option>
          {accounts
            .filter((a) => a.id !== from)
            .map((a) => (
              <option key={a.id} value={a.id}>
                {a.name} ({a.currency})
              </option>
            ))}
        </select>
      </label>
      {!sameCurrency && <p className="note bad">Both accounts must use the same currency. Cross-currency moves need an FX account.</p>}
      <label className="field" htmlFor="tr-amount">
        Amount in {currency}
        <input
          id="tr-amount"
          className="mono"
          inputMode="decimal"
          required
          value={amount}
          aria-invalid={amount !== '' && minor === null}
          aria-describedby="tr-amount-hint"
          onChange={(e) => setAmount(e.target.value)}
        />
        <span id="tr-amount-hint" className="hint">
          {amount !== '' && minor === null ? `Enter a positive amount${currency === 'IDR' ? ' in whole rupiah' : ' with at most 2 decimals'}.` : 'Commas are fine.'}
        </span>
      </label>
      <label className="field" htmlFor="tr-desc">
        Description <span className="hint">optional</span>
        <input id="tr-desc" maxLength={500} value={description} onChange={(e) => setDescription(e.target.value)} />
      </label>
      {error && <ErrorNote error={error} />}
    </Modal>
  )
}
