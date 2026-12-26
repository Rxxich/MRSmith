import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { BrowserRouter, Navigate, Route, Routes } from 'react-router-dom'
import '@fontsource-variable/golos-text'
import '@fontsource-variable/jetbrains-mono'
import './styles/tokens.css'
import './styles/base.css'
import './styles/controls.css'
import './styles/blocks.css'
import './styles/overlay.css'
import './styles/shell.css'
import './styles/charts.css'
import './styles/attention.css'
import './styles/nodes.css'
import './styles/rules.css'
import './styles/storage.css'
import './styles/security.css'
import './styles/map.css'
import { AuthProvider, useAuth } from './app/auth'
import { Shell } from './app/Shell'
import { Hints } from './ui/hint'
import { OverlayProvider } from './ui/overlay'
import { Crash } from './app/Crash'
import { Loading } from './ui/core'
import { Login } from './pages/Login'
import * as P from './app/pages'

// The server rewrites <base href> to the panel path; routes hang off it.
const basename = new URL(document.baseURI).pathname.replace(/\/$/, '') || '/'

function App() {
  const { me, ready, offline } = useAuth()
  if (!ready) return offline ? <Loading>Панель не отвечает, пробую снова…</Loading> : null
  if (!me) return <Login />
  return (
    <Routes>
      <Route element={<Shell />}>
        <Route index element={<P.Attention />} />
        <Route path="rulesets/new" element={<P.RulesetForm />} />
        <Route path="rulesets/:id/edit" element={<P.RulesetForm />} />
        <Route path="rulesets/:id?" element={<P.Rulesets />} />
        <Route path="convert" element={<P.Converter />} />
        <Route path="audit" element={<P.Audit />} />
        <Route path="storage" element={<P.Buckets />} />
        <Route path="mirror" element={<P.Mirrors />} />
        <Route path="storage/:bucket" element={<P.BucketBrowser />} />
        <Route path="settings" element={<P.Settings />} />
        <Route path="downloads" element={<P.Journal />} />
        <Route path="infra" element={<Navigate to="/infra/nodes" replace />} />
        <Route path="infra/nodes/:id?" element={<P.Nodes />} />
        <Route path="infra/certs" element={<P.Certs />} />
        <Route path="infra/certs/:id" element={<P.CertDetail />} />
        <Route path="infra/xray" element={<P.XrayLogs />} />
        <Route path="infra/torrents" element={<P.Torrents />} />
        <Route path="infra/security" element={<P.Security />} />
        <Route path="infra/protect" element={<P.Protect />} />
        <Route path="infra/map" element={<P.AttackMap />} />
        <Route path="infra/settings" element={<Navigate to="/settings?tab=nodes" replace />} />
        <Route path="*" element={<Navigate to="/" replace />} />
      </Route>
    </Routes>
  )
}

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <BrowserRouter basename={basename}>
      <OverlayProvider>
        <Crash>
          <AuthProvider>
            <App />
          </AuthProvider>
        </Crash>
        <Hints />
      </OverlayProvider>
    </BrowserRouter>
  </StrictMode>,
)
