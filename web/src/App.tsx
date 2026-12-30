import { useEffect, useState } from 'react'
import { NavLink, Link, Route, Routes, useLocation } from 'react-router'
import { api, ApiError, clearKey, getKey, setKey } from './api'
import { ErrorNote } from './ui'
import { Overview } from './pages/Overview'
import { Accounts, AccountDetail } from './pages/Accounts'
import { Transactions } from './pages/Transactions'
import { Payments } from './pages/Payments'
import { Reconciliation } from './pages/Reconciliation'
import { Webhooks } from './pages/Webhooks'

const links = [
  ['/', 'Overview'],
  ['/accounts', 'Accounts'],
  ['/transactions', 'Transactions'],
  ['/payments', 'Payments'],
  ['/reconciliation', 'Reconciliation'],
  ['/webhooks', 'Webhooks'],
] as const

export function App() {
  const [authed, setAuthed] = useState(() => getKey() !== '')
  const [menu, setMenu] = useState(false)
  const loc = useLocation()
  useEffect(() => setMenu(false), [loc.pathname])
  useEffect(() => {
    const out = () => {
      clearKey()
      setAuthed(false)
    }
    window.addEventListener('neraca:unauthorized', out)
    return () => window.removeEventListener('neraca:unauthorized', out)
  }, [])

  if (!authed) return <Login onDone={() => setAuthed(true)} />

  return (
    <>
      <header className="top">
        <div className="top-inner">
          <Link className="brand" to="/">
            Neraca<span>ledger console</span>
          </Link>
          <button className="btn small menu-btn" aria-expanded={menu} aria-controls="main-nav" onClick={() => setMenu(!menu)}>
            Menu
          </button>
          <nav id="main-nav" className={`nav${menu ? ' open' : ''}`} aria-label="Main">
            {links.map(([to, label]) => (
              <NavLink key={to} to={to} end={to === '/'}>
                {label}
              </NavLink>
            ))}
          </nav>
          <div className="top-actions">
            <button
              className="btn small"
              onClick={() => {
                clearKey()
                setAuthed(false)
              }}
            >
              Sign out
            </button>
          </div>
        </div>
      </header>
      <main>
        <Routes>
          <Route path="/" element={<Overview />} />
          <Route path="/accounts" element={<Accounts />} />
          <Route path="/accounts/:id" element={<AccountDetail />} />
          <Route path="/transactions" element={<Transactions />} />
          <Route path="/payments" element={<Payments />} />
          <Route path="/reconciliation" element={<Reconciliation />} />
          <Route path="/webhooks" element={<Webhooks />} />
          <Route
            path="*"
            element={
              <div className="empty">
                <strong>There is no page at {loc.pathname}.</strong>
                <NavLink to="/">Back to the overview</NavLink>
              </div>
            }
          />
        </Routes>
      </main>
    </>
  )
}

function Login({ onDone }: { onDone: () => void }) {
  const [key, setValue] = useState('')
  const [error, setError] = useState<ApiError>()
  const [busy, setBusy] = useState(false)
  return (
    <main className="login">
      <form
        className="sheet"
        onSubmit={async (e) => {
          e.preventDefault()
          setBusy(true)
          setError(undefined)
          try {
            await api('/v1/integrity', { key })
            setKey(key)
            onDone()
          } catch (err) {
            setError(err as ApiError)
          } finally {
            setBusy(false)
          }
        }}
      >
        <header>
          <h1>Neraca ledger console</h1>
        </header>
        <div className="body stack" style={{ gap: 16 }}>
          <p className="muted">Paste the server's API key (NERACA_API_KEY). It is kept in this browser tab only and cleared when you close it.</p>
          <label className="field" htmlFor="key">
            API key
            <input id="key" className="mono" type="password" autoComplete="off" required value={key} onChange={(e) => setValue(e.target.value)} />
          </label>
          {error && <ErrorNote error={error} />}
          <button className="btn primary" disabled={busy || key === ''}>
            {busy ? 'Checking key…' : 'Open the console'}
          </button>
        </div>
      </form>
    </main>
  )
}
