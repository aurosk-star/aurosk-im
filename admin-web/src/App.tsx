import { lazy, Suspense } from "react"
import { BrowserRouter, Navigate, Route, Routes } from "react-router-dom"

import { AuthProvider } from "@/components/auth-provider"
import { DashboardShell } from "@/components/dashboard-shell"
import { LoginPage } from "@/pages/LoginPage"

const OverviewPage = lazy(() =>
  import("@/pages/OverviewPage").then((m) => ({ default: m.OverviewPage }))
)
const OnlinePage = lazy(() =>
  import("@/pages/OnlinePage").then((m) => ({ default: m.OnlinePage }))
)
const NodesPage = lazy(() =>
  import("@/pages/NodesPage").then((m) => ({ default: m.NodesPage }))
)
const ConversationsPage = lazy(() =>
  import("@/pages/ConversationsPage").then((m) => ({
    default: m.ConversationsPage,
  }))
)
const GroupsPage = lazy(() =>
  import("@/pages/GroupsPage").then((m) => ({ default: m.GroupsPage }))
)
const UsersPage = lazy(() =>
  import("@/pages/UsersPage").then((m) => ({ default: m.UsersPage }))
)
const EventsPage = lazy(() =>
  import("@/pages/EventsPage").then((m) => ({ default: m.EventsPage }))
)
const LogsPage = lazy(() =>
  import("@/pages/LogsPage").then((m) => ({ default: m.LogsPage }))
)
const RateLimitPage = lazy(() =>
  import("@/pages/RateLimitPage").then((m) => ({ default: m.RateLimitPage }))
)

const basename = (import.meta.env.BASE_URL || "/").replace(/\/$/, "") || "/"

function RouteFallback() {
  return (
    <div className="flex h-full min-h-40 items-center justify-center text-sm text-muted-foreground">
      加载中...
    </div>
  )
}

export function App() {
  return (
    <BrowserRouter basename={basename}>
      <AuthProvider>
        <Suspense fallback={<RouteFallback />}>
          <Routes>
            <Route path="/login" element={<LoginPage />} />
            <Route element={<DashboardShell />}>
              <Route index element={<Navigate to="/overview" replace />} />
              <Route path="/overview" element={<OverviewPage />} />
              <Route path="/online" element={<OnlinePage />} />
              <Route path="/nodes" element={<NodesPage />} />
              <Route path="/conversations" element={<ConversationsPage />} />
              <Route path="/groups" element={<GroupsPage />} />
              <Route path="/users" element={<UsersPage />} />
              <Route path="/events" element={<EventsPage />} />
              <Route path="/logs" element={<LogsPage />} />
              <Route path="/rate-limit" element={<RateLimitPage />} />
            </Route>
            <Route path="*" element={<Navigate to="/overview" replace />} />
          </Routes>
        </Suspense>
      </AuthProvider>
    </BrowserRouter>
  )
}

export default App
