import { createBrowserRouter, Navigate, useLocation } from 'react-router-dom'
import { LoginPage } from '@/pages/LoginPage'
import { WorkPage } from '@/pages/WorkPage'

/** 旧 /work 书签进首页，保留 search 与 hash（含 `#s/<sessionId>`）。 */
function RedirectWorkToHome() {
  const { search, hash } = useLocation()
  return <Navigate to={{ pathname: '/', search, hash }} replace />
}

/**
 * 路由：/ 工作台、/login；旧 /work 等路径回首页。
 */
export const router = createBrowserRouter([
  { path: '/login', element: <LoginPage /> },
  { path: '/', element: <WorkPage /> },
  { path: '/settings/models', element: <WorkPage /> },
  { path: '/settings/nodes', element: <WorkPage /> },
  { path: '/tasks', element: <WorkPage /> },
  { path: '/settings/memory', element: <WorkPage /> },
  { path: '/admin', element: <Navigate to="/" replace /> },
  { path: '/admin/*', element: <Navigate to="/" replace /> },
  { path: '/work', element: <RedirectWorkToHome /> },
  { path: '/tasks', element: <Navigate to="/" replace /> },
  { path: '/workspace', element: <Navigate to="/" replace /> },
  { path: '/workspace/*', element: <Navigate to="/" replace /> },
])
