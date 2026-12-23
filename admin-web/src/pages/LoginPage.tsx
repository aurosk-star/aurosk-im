import * as React from "react"
import { Navigate, useNavigate } from "react-router-dom"
import { KeyRoundIcon, MessageSquareIcon, ShieldCheckIcon } from "lucide-react"

import { useAdminAuth } from "@/components/auth-provider"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import {
  Field,
  FieldDescription,
  FieldGroup,
  FieldLabel,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"

export function LoginPage() {
  const navigate = useNavigate()
  const { ready, token, login } = useAdminAuth()
  const [mode, setMode] = React.useState<"admin" | "app">("admin")
  const [username, setUsername] = React.useState("admin")
  const [password, setPassword] = React.useState("")
  const [appId, setAppId] = React.useState("")
  const [appKey, setAppKey] = React.useState("")
  const [error, setError] = React.useState("")
  const [submitting, setSubmitting] = React.useState(false)

  if (ready && token) {
    return <Navigate to="/overview" replace />
  }

  async function onSubmit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setError("")
    if (mode === "admin") {
      if (!username.trim() || !password) {
        setError("请输入管理员账号和密码")
        return
      }
    } else if (!appId.trim() || !appKey) {
      setError("请输入应用 ID 和应用密钥")
      return
    }
    setSubmitting(true)
    try {
      await login(
        mode === "admin"
          ? { username: username.trim(), password }
          : { app_id: appId.trim(), app_key: appKey }
      )
      navigate("/overview", { replace: true })
    } catch (err) {
      setError(err instanceof Error ? err.message : "登录失败")
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <div className="flex min-h-svh items-center justify-center bg-muted/30 p-4">
      <Card className="w-full max-w-md">
        <CardHeader className="items-center text-center">
          <div className="mb-2 flex size-12 items-center justify-center rounded-2xl bg-primary text-primary-foreground">
            <MessageSquareIcon className="size-6" />
          </div>
          <CardTitle className="text-xl">Aurosk IM 监控台</CardTitle>
          <CardDescription>独立多租户 IM 服务内置管理后台</CardDescription>
        </CardHeader>
        <CardContent>
          <form onSubmit={onSubmit} className="flex flex-col gap-5">
            <Tabs
              value={mode}
              onValueChange={(value) => {
                setMode(String(value) === "app" ? "app" : "admin")
                setError("")
              }}
            >
              <TabsList className="w-full">
                <TabsTrigger value="admin" className="flex-1">
                  <ShieldCheckIcon data-icon="inline-start" />
                  管理员登录
                </TabsTrigger>
                <TabsTrigger value="app" className="flex-1">
                  <KeyRoundIcon data-icon="inline-start" />
                  应用凭证登录
                </TabsTrigger>
              </TabsList>
              <TabsContent value="admin" className="pt-4">
                <FieldGroup>
                  <Field>
                    <FieldLabel htmlFor="login-username">管理员账号</FieldLabel>
                    <Input
                      id="login-username"
                      value={username}
                      onChange={(event) => setUsername(event.target.value)}
                      placeholder="请输入管理员账号"
                      autoComplete="username"
                    />
                  </Field>
                  <Field>
                    <FieldLabel htmlFor="login-password">密码</FieldLabel>
                    <Input
                      id="login-password"
                      type="password"
                      value={password}
                      onChange={(event) => setPassword(event.target.value)}
                      placeholder="请输入管理员密码"
                      autoComplete="current-password"
                    />
                    <FieldDescription>
                      管理员可查看并切换所有应用。
                    </FieldDescription>
                  </Field>
                </FieldGroup>
              </TabsContent>
              <TabsContent value="app" className="pt-4">
                <FieldGroup>
                  <Field>
                    <FieldLabel htmlFor="login-app-id">应用 ID</FieldLabel>
                    <Input
                      id="login-app-id"
                      value={appId}
                      onChange={(event) => setAppId(event.target.value)}
                      placeholder="例如 heart"
                      autoComplete="off"
                    />
                  </Field>
                  <Field>
                    <FieldLabel htmlFor="login-app-key">应用密钥</FieldLabel>
                    <Input
                      id="login-app-key"
                      type="password"
                      value={appKey}
                      onChange={(event) => setAppKey(event.target.value)}
                      placeholder="请输入应用密钥"
                      autoComplete="off"
                    />
                    <FieldDescription>
                      应用凭证仅可查看对应应用的数据。
                    </FieldDescription>
                  </Field>
                </FieldGroup>
              </TabsContent>
            </Tabs>

            {error ? (
              <Alert variant="destructive">
                <AlertTitle>登录失败</AlertTitle>
                <AlertDescription>{error}</AlertDescription>
              </Alert>
            ) : null}

            <Button type="submit" disabled={submitting} className="w-full">
              {submitting ? (
                <Spinner data-icon="inline-start" />
              ) : (
                <ShieldCheckIcon data-icon="inline-start" />
              )}
              {submitting ? "登录中..." : "登录"}
            </Button>
          </form>
        </CardContent>
      </Card>
    </div>
  )
}
