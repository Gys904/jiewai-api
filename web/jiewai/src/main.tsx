import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { BrowserRouter } from 'react-router'
import './index.css'
import './locales'
import App from './App.tsx'
import { AuthProvider } from './contexts/AuthProvider.tsx'
import { StatusProvider } from './contexts/StatusProvider.tsx'

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <BrowserRouter>
      <StatusProvider>
        <AuthProvider>
          <App />
        </AuthProvider>
      </StatusProvider>
    </BrowserRouter>
  </StrictMode>,
)
