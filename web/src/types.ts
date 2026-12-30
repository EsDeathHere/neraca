export type Account = {
  id: string
  name: string
  currency: string
  normal_balance: 'debit' | 'credit'
  allow_negative: boolean
  balance: number
  created_at: string
}

export type Entry = {
  id: number
  transaction_id: string
  account_id: string
  direction: 'debit' | 'credit'
  amount: number
  currency: string
  balance_after: number
}

export type AccountEntry = Entry & { description: string; created_at: string }

export type Transaction = {
  id: string
  description: string
  reference: string | null
  reversal_of: string | null
  reversed_by: string | null
  created_at: string
  entries: Entry[]
}

export type Payment = {
  id: string
  account_id: string
  amount: number
  currency: string
  status: 'pending' | 'succeeded' | 'failed'
  provider_ref: string
  transaction_id: string | null
  reconciled_at: string | null
  created_at: string
}

export type ReconItem = {
  id: number
  run_id: string
  kind: 'matched' | 'missing_in_ledger' | 'amount_mismatch' | 'missing_in_report'
  provider_ref: string
  payment_id: string | null
  report_amount: number | null
  ledger_amount: number | null
  currency: string
  resolved_at: string | null
}

export type ReconRun = {
  id: string
  rows: number
  matched: number
  mismatched: number
  created_at: string
  items?: ReconItem[]
}

export type Endpoint = { id: string; url: string; secret?: string; created_at: string }

export type Delivery = {
  id: number
  event_id: string
  event_type: string
  endpoint_id: string
  endpoint_url: string
  status: 'pending' | 'succeeded' | 'dead'
  attempts: number
  next_attempt_at: string
  last_status_code: number | null
  last_error: string | null
  updated_at: string
}

export type Integrity = {
  ok: boolean
  drift: { account_id: string; cached_balance: number; entry_sum: number }[]
  currencies: { currency: string; debits: number; credits: number }[]
  checked_at: string
}

export type List<T> = { data: T[]; next_before?: string }
