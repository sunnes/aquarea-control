import { useEffect } from 'react'
import { Navigate, Route, Routes, useNavigate } from 'react-router'
import { setUnauthorizedHandler } from './api'
import Login from './pages/Login'
import Dashboard from './pages/Dashboard'
import Shell from './Shell'
import Parameters from './pages/Parameters'
import Tasks from './pages/Tasks'
import History from './pages/History'
import Settings from './pages/Settings'

export default function App() {
  const navigate = useNavigate()
  useEffect(() => {
    setUnauthorizedHandler(() => navigate('/login', { replace: true }))
    return () => setUnauthorizedHandler(() => {})
  }, [navigate])

  return (
    <Routes>
      <Route path="/login" element={<Login />} />
      <Route element={<Shell />}>
        <Route index element={<Dashboard />} />
        <Route path="parameters" element={<Parameters />} />
        <Route path="control" element={<Navigate to="/parameters" replace />} />
        <Route path="tasks" element={<Tasks />} />
        <Route path="rule" element={<Navigate to="/tasks" replace />} />
        <Route path="history" element={<History />} />
        <Route path="settings" element={<Settings />} />
      </Route>
      <Route path="*" element={<Navigate to="/" replace />} />
    </Routes>
  )
}
