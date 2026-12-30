// Amounts are integers in the currency's smallest unit used by the API.
// IDR is stored in whole rupiah, as Indonesian gateways (Midtrans, Xendit) do.
const exponents: Record<string, number> = { IDR: 0, JPY: 0, KRW: 0, VND: 0 }

export const exponent = (currency: string) => exponents[currency] ?? 2

export function formatMoney(minor: number, currency: string): string {
  const e = exponent(currency)
  return new Intl.NumberFormat('en-US', { minimumFractionDigits: e, maximumFractionDigits: e }).format(minor / 10 ** e)
}

// parseMoney turns user input like "1,250.50" into minor units, or null.
export function parseMoney(input: string, currency: string): number | null {
  const clean = input.replace(/[,\s_]/g, '')
  const e = exponent(currency)
  const re = e === 0 ? /^\d+$/ : new RegExp(`^\\d+(\\.\\d{1,${e}})?$`)
  if (!re.test(clean)) return null
  const [whole, frac = ''] = clean.split('.')
  const n = Number(whole) * 10 ** e + Number(frac.padEnd(e, '0') || 0)
  return Number.isSafeInteger(n) && n > 0 ? n : null
}

export function formatTime(iso: string): string {
  return new Date(iso).toLocaleString('en-GB', { day: '2-digit', month: 'short', hour: '2-digit', minute: '2-digit', second: '2-digit' })
}
