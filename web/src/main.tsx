import { useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import { Eye, EyeOff, Loader2, Rss } from "lucide-react";
import { mutate, SWRConfig } from "swr";
import { Toaster } from "sonner";
import { createApi, createSession } from "./api.ts";
import { Dashboard } from "./components/dashboard/dashboard.tsx";
import { Button } from "./components/ui/button.tsx";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
} from "./components/ui/card.tsx";
import { Input } from "./components/ui/input.tsx";
import { Label } from "./components/ui/label.tsx";
import { useTheme } from "./lib/theme.ts";
import "./style.css";

function App() {
  const { theme } = useTheme();
  const [session, setSession] = useState<
    "checking" | "signed-in" | "signed-out"
  >("checking");
  const [pending, setPending] = useState(false);
  const [showPassword, setShowPassword] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    const expired = () => {
      void mutate(() => true, undefined, { revalidate: false });
      setSession("signed-out");
      setError("登录已过期，请重新输入管理密码");
    };
    const signedOut = () => {
      void mutate(() => true, undefined, { revalidate: false });
      setSession("signed-out");
      setError("");
    };
    globalThis.addEventListener("session-expired", expired);
    globalThis.addEventListener("session-signed-out", signedOut);
    createApi()("/status", "GET", undefined, controller.signal).then(() => {
      if (!controller.signal.aborted) setSession("signed-in");
    }).catch((cause) => {
      if (!controller.signal.aborted) {
        setSession("signed-out");
        if (cause?.status !== 401) setError(cause.message);
      }
    });
    return () => {
      controller.abort();
      globalThis.removeEventListener("session-expired", expired);
      globalThis.removeEventListener("session-signed-out", signedOut);
    };
  }, []);

  if (session === "signed-in") {
    return (
      <SWRConfig value={{ shouldRetryOnError: false }}>
        <Dashboard />
        <Toaster theme={theme} mobileOffset={{ bottom: "4.75rem" }} />
      </SWRConfig>
    );
  }

  return (
    <main className="relative flex min-h-dvh items-center justify-center overflow-hidden bg-background px-4 py-10">
      <div
        aria-hidden="true"
        className="pointer-events-none absolute inset-x-0 top-0 h-72 bg-[radial-gradient(ellipse_at_top,color-mix(in_oklab,var(--primary)_9%,transparent),transparent_70%)]"
      />
      <Card className="relative w-full max-w-[380px] gap-6 border-border/80 bg-card py-7 shadow-sm">
        <CardHeader className="gap-4 text-center">
          <div className="mx-auto flex size-11 items-center justify-center rounded-xl bg-primary text-primary-foreground shadow-xs">
            <Rss className="size-5" aria-hidden="true" />
          </div>
          <div className="flex flex-col gap-1.5">
            <h1
              data-slot="card-title"
              className="text-xl leading-none font-semibold tracking-tight text-balance"
            >
              登录 PushRSS
            </h1>
            <CardDescription className="text-pretty">
              管理订阅源、推送渠道与推送记录
            </CardDescription>
          </div>
        </CardHeader>
        <CardContent>
          {session === "checking"
            ? (
              <p
                role="status"
                className="flex items-center justify-center gap-2 py-2 text-sm text-muted-foreground"
              >
                <Loader2 className="size-4 animate-spin" aria-hidden="true" />
                正在检查登录状态…
              </p>
            )
            : (
              <form
                className="flex flex-col gap-5"
                onSubmit={async (event) => {
                  event.preventDefault();
                  const password = String(
                    new FormData(event.currentTarget).get("password") ?? "",
                  );
                  setPending(true);
                  setError("");
                  try {
                    await createSession(password);
                    setSession("signed-in");
                  } catch (cause) {
                    setError(
                      cause instanceof Error ? cause.message : "登录失败",
                    );
                  } finally {
                    setPending(false);
                  }
                }}
              >
                <input
                  type="text"
                  name="username"
                  value="admin"
                  readOnly
                  autoComplete="username"
                  tabIndex={-1}
                  aria-hidden="true"
                  className="sr-only"
                />
                <div className="flex flex-col gap-2">
                  <Label htmlFor="password">管理密码</Label>
                  <div className="relative">
                    <Input
                      id="password"
                      name="password"
                      type={showPassword ? "text" : "password"}
                      autoComplete="current-password"
                      enterKeyHint="done"
                      required
                      aria-invalid={error ? true : undefined}
                      aria-describedby={error ? "login-error" : undefined}
                      placeholder="请输入管理密码"
                      className="h-10 bg-background/60 pr-10"
                    />
                    <button
                      type="button"
                      onClick={() => setShowPassword((prev) => !prev)}
                      aria-label={showPassword ? "隐藏密码" : "显示密码"}
                      aria-pressed={showPassword}
                      className="absolute right-1.5 top-1/2 inline-flex size-7 -translate-y-1/2 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                    >
                      {showPassword
                        ? <EyeOff className="size-4" aria-hidden="true" />
                        : <Eye className="size-4" aria-hidden="true" />}
                    </button>
                  </div>
                </div>
                {error && (
                  <p
                    id="login-error"
                    role="alert"
                    className="rounded-lg border border-destructive/20 bg-destructive/8 px-3 py-2 text-sm text-destructive"
                  >
                    {error}
                  </p>
                )}
                <Button type="submit" disabled={pending} className="h-10 w-full">
                  {pending && (
                    <Loader2 className="animate-spin" aria-hidden="true" />
                  )}
                  {pending ? "登录中…" : "登录"}
                </Button>
              </form>
            )}
        </CardContent>
      </Card>
    </main>
  );
}

createRoot(document.getElementById("root")!).render(<App />);
