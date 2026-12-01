import { Navigate, Route, Routes } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { useAuth } from '@/hooks/useAuth'
import { api } from '@/services/api'
import type { SetupStatus } from '@/types'
import { AppLayout } from '@/layouts/AppLayout'
import { LoginPage } from '@/pages/LoginPage'
import { SetupWizard } from '@/pages/SetupWizard'
import { DashboardPage } from '@/pages/DashboardPage'
import { AgentsPage } from '@/pages/AgentsPage'
import { TasksPage } from '@/pages/TasksPage'
import { ConflictsPage, LocksPage } from '@/pages/CollaborationPages'
import { ContextsPage, DecisionsPage, MessagesPage, ResourcesPage } from '@/pages/KnowledgePages'
import {
  ActivityPage, ApiKeysPage, AuditPage, HealthPage, MCPPage, RolesPage, SettingsPage, UsersPage, WorkspacesPage,
} from '@/pages/AdminPages'
import { Loading } from '@/components/States'

function RequireAuth({ children }: { children: React.ReactNode }) {
  const { user, loading } = useAuth()
  if (loading) return <Loading className="mx-auto mt-24 max-w-sm justify-center" label="Checking session" />
  if (!user) return <Navigate to="/login" replace />
  return <>{children}</>
}

export function AppRoutes() {
  const { data: status, isLoading } = useQuery({
    queryKey: ['setup-status'],
    queryFn: () => api.get<SetupStatus>('/api/v1/setup/status'),
    retry: 1,
  })

  if (isLoading) return <Loading className="mx-auto mt-24 max-w-sm justify-center" label="Starting AgentCollab" />

  const installed = status?.installed ?? false

  return (
    <Routes>
      <Route path="/setup" element={installed ? <Navigate to="/login" replace /> : <SetupWizard />} />
      <Route path="/login" element={<LoginPage />} />
      <Route
        element={
          <RequireAuth>
            <AppLayout />
          </RequireAuth>
        }
      >
        <Route path="/" element={<DashboardPage />} />
        <Route path="/workspaces" element={<WorkspacesPage />} />
        <Route path="/agents" element={<AgentsPage />} />
        <Route path="/tasks" element={<TasksPage />} />
        <Route path="/resources" element={<ResourcesPage />} />
        <Route path="/messages" element={<MessagesPage />} />
        <Route path="/contexts" element={<ContextsPage />} />
        <Route path="/decisions" element={<DecisionsPage />} />
        <Route path="/locks" element={<LocksPage />} />
        <Route path="/conflicts" element={<ConflictsPage />} />
        <Route path="/activity" element={<ActivityPage />} />
        <Route path="/users" element={<UsersPage />} />
        <Route path="/roles" element={<RolesPage />} />
        <Route path="/api-keys" element={<ApiKeysPage />} />
        <Route path="/mcp-connections" element={<MCPPage />} />
        <Route path="/settings" element={<SettingsPage />} />
        <Route path="/health" element={<HealthPage />} />
        <Route path="/audit" element={<AuditPage />} />
      </Route>
      <Route path="*" element={<Navigate to={installed ? '/' : '/setup'} replace />} />
    </Routes>
  )
}
