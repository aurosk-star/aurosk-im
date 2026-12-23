import { describe, expect, it } from "vitest"

import {
  formatDecimal,
  formatNumber,
  formatPayload,
  formatTime,
  formatUptime,
  pad2,
} from "./format"

describe("format helpers", () => {
  it("pads numbers", () => {
    expect(pad2(3)).toBe("03")
    expect(pad2(12)).toBe("12")
  })

  it("formats time and handles invalid values", () => {
    const date = new Date(2026, 0, 2, 3, 4, 5)
    expect(formatTime(date.toISOString())).toBe("2026-01-02 03:04:05")
    expect(formatTime("")).toBe("-")
    expect(formatTime(null)).toBe("-")
    expect(formatTime("not-a-date")).toBe("-")
    expect(formatTime("0001-01-01T00:00:00Z")).toBe("-")
  })

  it("formats numbers and decimals", () => {
    expect(formatNumber(null)).toBe("-")
    expect(formatNumber(1234.6)).toBe("1,235")
    expect(formatNumber(Number.NaN)).toBe("-")
    expect(formatDecimal(1.234, 2)).toBe("1.23")
    expect(formatDecimal(undefined)).toBe("-")
  })

  it("formats uptime", () => {
    expect(formatUptime(0)).toBe("0秒")
    expect(formatUptime(65)).toBe("1分 5秒")
    expect(formatUptime(3661)).toBe("1小时 1分 1秒")
    expect(formatUptime(90061)).toBe("1天 1小时 1分 1秒")
  })

  it("formats payload", () => {
    expect(formatPayload(null)).toBe("-")
    expect(formatPayload('{"a":1}')).toBe('{\n  "a": 1\n}')
    expect(formatPayload("plain")).toBe("plain")
    expect(formatPayload({ b: 2 })).toBe('{\n  "b": 2\n}')
  })
})
