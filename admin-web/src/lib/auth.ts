import type { StoredSession } from "@/lib/api"
import type { AdminAppInfo } from "@/lib/types"

export const EMPTY_SESSION: StoredSession = {
  token: "",
  role: "",
  appId: "",
  username: "",
  appName: "",
  selectedApp: "",
}

export const AUTO_ROUTES = new Set([
  "/overview",
  "/online",
  "/nodes",
  "/conversations",
  "/groups",
  "/users",
  "/events",
  "/logs",
])

export function normalizeSession(
  session: StoredSession,
  apps: AdminAppInfo[]
): StoredSession {
  if (session.role === "admin") {
    const valid = apps.some((app) => app.id === session.selectedApp)
    const selectedApp = valid
      ? session.selectedApp
      : (apps[0]?.id ?? session.selectedApp)
    return { ...session, selectedApp }
  }
  const own = apps.find((app) => app.id === session.appId) ?? apps[0]
  if (!own) return session
  return {
    ...session,
    appId: session.appId || own.id,
    appName: own.name || own.id,
  }
}
