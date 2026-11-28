import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { BrowserRouter } from 'react-router'
import App from './App'
import './styles.css'
import { applyStoredTheme } from './theme'

// Before the first paint, so a chosen theme does not flash the other one.
applyStoredTheme()

// The router works below the base path the app was built for ("/aquarea/"
// gives basename "/aquarea"; "/" gives "").
const basename = import.meta.env.BASE_URL.replace(/\/+$/, '')

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <BrowserRouter basename={basename}>
      <App />
    </BrowserRouter>
  </StrictMode>,
)
