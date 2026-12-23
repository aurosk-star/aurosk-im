import { describe, expect, it } from "vitest"

import type { StoredSession } from "./api"
import { AUTO_ROUTES, EMPTY_SESSION, normalizeSession } from "./auth"
import type { AdminAppInfo } from "./types"

const apps: AdminAppInfo[] = [
  {
    id: "app-a",
    name: "App A",
    disabled: false,
    created_at: "2026-01-01T00:00:00Z",
    rate_limit: { per_minute: 30, per_day: 500 },
  },
  {
    id: "app-b",
    name: "App B",
    disabled: false,
    created_at: "2026-01-01T00:00:00Z",
    rate_limit: { per_minute: 30, per_day: 500 },
  },
]

function session(overrides: Partial<StoredSession> = {}): StoredSession {
  return { ...EMPTY_SESSION, token: "t", ...overrides }
}

describe("auth helpers", () => {
  it("keeps valid admin selected app", () => {
    const next = normalizeSession(
      session({ role: "admin", selectedApp: "app-b" }),
      apps
    )
    expect(next.selectedApp).toBe("app-b")
  })

  it("falls back to first app for admin when selection is invalid", () => {
    const next = normalizeSession(
      session({ role: "admin", selectedApp: "missing" }),
      apps
    )
    expect(next.selectedApp).toBe("app-a")
    const empty = normalizeSession(
      session({ role: "admin", selectedApp: "missing" }),
      []
    )
    expect(empty.selectedApp).toBe("missing")
  })

  it("normalizes app sessions", () => {
    const own = normalizeSession(session({ role: "app", appId: "app-b" }), apps)
    expect(own.appId).toBe("app-b")
    expect(own.appName).toBe("App B")

    const fallback = normalizeSession(session({ role: "app" }), apps)
    expect(fallback.appId).toBe("app-a")
    expect(fallback.appName).toBe("App A")

    const noApps = normalizeSession(session({ role: "app", appId: "app-b" }), [])
    expect(noApps.appId).toBe("app-b")
  })

  it("exposes auto refresh routes", () => {
    expect(AUTO_ROUTES.has("/groups")).toBe(true)
    expect(AUTO_ROUTES.has("/login")).toBe(false)
  })
})
