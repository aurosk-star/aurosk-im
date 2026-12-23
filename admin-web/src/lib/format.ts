export function pad2(value: number) {
  return String(value).padStart(2, "0")
}

export function formatTime(value?: string | null) {
  if (!value) return "-"
  const date = new Date(value)
  if (Number.isNaN(date.getTime()) || date.getFullYear() <= 1) return "-"
  return `${date.getFullYear()}-${pad2(date.getMonth() + 1)}-${pad2(
    date.getDate()
  )} ${pad2(date.getHours())}:${pad2(date.getMinutes())}:${pad2(
    date.getSeconds()
  )}`
}

export function formatNumber(value?: number | null) {
  if (value === null || value === undefined) return "-"
  const num = Number(value)
  if (!Number.isFinite(num)) return "-"
  return Math.round(num).toLocaleString("en-US")
}

export function formatDecimal(value?: number | null, digits = 1) {
  if (value === null || value === undefined) return "-"
  const num = Number(value)
  if (!Number.isFinite(num)) return "-"
  return num.toFixed(digits)
}

export function formatUptime(seconds?: number | null) {
  const total = Math.max(0, Math.floor(Number(seconds) || 0))
  const days = Math.floor(total / 86400)
  const hours = Math.floor((total % 86400) / 3600)
  const minutes = Math.floor((total % 3600) / 60)
  const secs = total % 60
  const parts: string[] = []
  if (days > 0) parts.push(`${days}天`)
  if (hours > 0 || days > 0) parts.push(`${hours}小时`)
  if (minutes > 0 || hours > 0 || days > 0) parts.push(`${minutes}分`)
  parts.push(`${secs}秒`)
  return parts.join(" ")
}

export function formatPayload(payload: unknown) {
  if (payload === null || payload === undefined) return "-"
  if (typeof payload === "string") {
    try {
      return JSON.stringify(JSON.parse(payload), null, 2)
    } catch {
      return payload
    }
  }
  try {
    return JSON.stringify(payload, null, 2)
  } catch {
    return String(payload)
  }
}
