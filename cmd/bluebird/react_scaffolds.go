package main

import (
	"path/filepath"
)

func generateReactAuthPages(force bool) error {
	pages := map[string]string{
		"resources/react/pages/Auth/Login.tsx": `import React from "react";
import { Link, useForm } from "@bluebird";

export default function Login({ from = "" }: { from?: string }) {
  const form = useForm({ email: "", password: "", from });

  const onSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    await form.post("/login").catch(() => {}); // the errors are shown below
  };

  return (
    <div className="mx-auto flex min-h-screen max-w-md items-center px-4">
      <div className="w-full rounded-xl border border-border bg-card p-6 shadow-xs">
        <h1 className="text-xl font-semibold text-foreground">Iniciar sesión</h1>
        <p className="mt-1 text-sm text-muted-foreground">Ingresá tus credenciales para continuar.</p>
        <form onSubmit={onSubmit} className="mt-6 space-y-4">
          <div>
            <label htmlFor="f-email" className="block text-sm font-medium text-foreground">Email</label>
            <input
              id="f-email"
              type="email"
              required
              value={form.data.email}
              onChange={(e) => form.setData("email", e.target.value)}
              className="mt-1 h-9 w-full rounded-md border border-input bg-background px-3 text-sm"
            />
            {form.errors.email && <p className="mt-1 text-xs text-destructive">{form.errors.email}</p>}
          </div>
          <div>
            <label htmlFor="f-password" className="block text-sm font-medium text-foreground">Contraseña</label>
            <input
              id="f-password"
              type="password"
              required
              value={form.data.password}
              onChange={(e) => form.setData("password", e.target.value)}
              className="mt-1 h-9 w-full rounded-md border border-input bg-background px-3 text-sm"
            />
            {form.errors.password && <p className="mt-1 text-xs text-destructive">{form.errors.password}</p>}
          </div>
          {form.message && Object.keys(form.errors).length === 0 && <p role="alert" className="text-sm text-destructive">{form.message}</p>}
          <button
            type="submit"
            disabled={form.processing}
            className="h-9 w-full rounded-md bg-primary text-sm font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
          >
            {form.processing ? "Ingresando…" : "Ingresar"}
          </button>
        </form>
        <p className="mt-4 text-center text-sm">
          <Link href="/forgot-password" className="text-muted-foreground underline">¿Olvidaste tu contraseña?</Link>
        </p>
        <p className="mt-4 text-center text-sm text-muted-foreground">
          ¿No tenés cuenta? <Link href="/register" className="text-primary underline">Crear cuenta</Link>
        </p>
      </div>
    </div>
  );
}
`,
		"resources/react/pages/Auth/Register.tsx": `import React from "react";
import { Link, useForm } from "@bluebird";

export default function Register() {
  const form = useForm({ name: "", email: "", password: "", password_confirmation: "" });

  const onSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    await form.post("/register").catch(() => {}); // the errors are shown below
  };

  return (
    <div className="mx-auto flex min-h-screen max-w-md items-center px-4">
      <div className="w-full rounded-xl border border-border bg-card p-6 shadow-xs">
        <h1 className="text-xl font-semibold text-foreground">Crear cuenta</h1>
        <form onSubmit={onSubmit} className="mt-6 space-y-4">
          <div>
            <label htmlFor="f-name" className="block text-sm font-medium">Nombre</label>
            <input
              id="f-name"
              required
              value={form.data.name}
              onChange={(e) => form.setData("name", e.target.value)}
              className="mt-1 h-9 w-full rounded-md border border-input bg-background px-3 text-sm"
            />
            {form.errors.name && <p className="mt-1 text-xs text-destructive">{form.errors.name}</p>}
          </div>
          <div>
            <label htmlFor="f-email" className="block text-sm font-medium">Email</label>
            <input
              id="f-email"
              type="email"
              required
              value={form.data.email}
              onChange={(e) => form.setData("email", e.target.value)}
              className="mt-1 h-9 w-full rounded-md border border-input bg-background px-3 text-sm"
            />
            {form.errors.email && <p className="mt-1 text-xs text-destructive">{form.errors.email}</p>}
          </div>
          <div>
            <label htmlFor="f-password" className="block text-sm font-medium">Contraseña</label>
            <input
              id="f-password"
              type="password"
              autoComplete="new-password"
              required
              value={form.data.password}
              onChange={(e) => form.setData("password", e.target.value)}
              className="mt-1 h-9 w-full rounded-md border border-input bg-background px-3 text-sm"
            />
            {form.errors.password && <p className="mt-1 text-xs text-destructive">{form.errors.password}</p>}
          </div>
          <div>
            <label htmlFor="f-password_confirmation" className="block text-sm font-medium">Repetir contraseña</label>
            <input
              id="f-password_confirmation"
              type="password"
              autoComplete="new-password"
              required
              value={form.data.password_confirmation}
              onChange={(e) => form.setData("password_confirmation", e.target.value)}
              className="mt-1 h-9 w-full rounded-md border border-input bg-background px-3 text-sm"
            />
            {form.errors.password_confirmation && <p className="mt-1 text-xs text-destructive">{form.errors.password_confirmation}</p>}
          </div>
          {form.message && Object.keys(form.errors).length === 0 && <p role="alert" className="text-sm text-destructive">{form.message}</p>}
          <button
            type="submit"
            disabled={form.processing}
            className="h-9 w-full rounded-md bg-primary text-sm font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
          >
            {form.processing ? "Creando…" : "Crear cuenta"}
          </button>
        </form>
        <p className="mt-4 text-center text-sm text-muted-foreground">
          ¿Ya tenés cuenta? <Link href="/login" className="text-primary underline">Iniciar sesión</Link>
        </p>
      </div>
    </div>
  );
}
`,
		"resources/react/pages/Auth/TwoFactor.tsx": `import React from "react";
import { useForm } from "@bluebird";

export default function TwoFactor() {
  const form = useForm({ code: "" });
  const onSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    await form.post("/login/2fa").catch(() => {}); // the errors are shown below
  };

  return (
    <div className="mx-auto flex min-h-screen max-w-md items-center px-4">
      <div className="w-full rounded-xl border border-border bg-card p-6 shadow-xs">
        <h1 className="text-xl font-semibold">Verificación 2FA</h1>
        <p className="mt-1 text-sm text-muted-foreground">Ingresá el código de 6 dígitos de Google Authenticator o un código de recuperación.</p>
        <form onSubmit={onSubmit} className="mt-6 space-y-4">
          <label htmlFor="f-code" className="sr-only">Código 2FA</label>
          <input
            id="f-code"
            autoFocus
            required
            placeholder="000000"
            value={form.data.code}
            onChange={(e) => form.setData("code", e.target.value)}
            className="h-10 w-full rounded-md border border-input bg-background px-3 text-center font-mono text-lg tracking-widest"
          />
          {form.errors.code && <p className="text-xs text-destructive">{form.errors.code}</p>}
          {form.message && Object.keys(form.errors).length === 0 && <p role="alert" className="text-sm text-destructive">{form.message}</p>}
          <button type="submit" disabled={form.processing} className="h-9 w-full rounded-md bg-primary text-sm font-medium text-primary-foreground">
            Verificar
          </button>
        </form>
      </div>
    </div>
  );
}
`,
		"resources/react/pages/Auth/Account2FA.tsx": `import React, { useState } from "react";
import { useForm } from "@bluebird";

export default function Account2FA({ enabled, secret, qrSVG }: { enabled: boolean; secret?: string; qrSVG?: string }) {
  const form = useForm({ code: "" });
  // The server sends the recovery codes only once, when 2FA is enabled.
  const [recoveryCodes, setRecoveryCodes] = useState<string[]>([]);
  const enable = async (e: React.FormEvent) => {
    e.preventDefault();
    const res = await form.post<{ recoveryCodes?: string[] }>("/account/2fa/enable").catch(() => null);
    if (res?.recoveryCodes) {
      setRecoveryCodes(res.recoveryCodes);
      form.reset();
    }
  };
  const disable = async (e: React.FormEvent) => {
    e.preventDefault();
    if (await form.post("/account/2fa/disable").catch(() => null)) {
      setRecoveryCodes([]);
      form.reset();
    }
  };

  return (
    <div className="mx-auto max-w-xl px-4 py-10">
      <div className="rounded-xl border border-border bg-card p-6 shadow-xs space-y-4">
        <h1 className="text-xl font-semibold">Autenticación en dos pasos (2FA)</h1>
        {enabled || recoveryCodes.length > 0 ? (
          <>
            <p className="text-sm text-emerald-600 dark:text-emerald-400">2FA está activo con Google Authenticator.</p>
            {recoveryCodes.length > 0 && <p className="text-sm">Guardá estos códigos de recuperación: no se vuelven a mostrar.</p>}
            {recoveryCodes.length > 0 && (
              <div className="grid grid-cols-2 gap-2 rounded-lg border border-border bg-muted p-3 font-mono text-xs">
                {recoveryCodes.map((c) => <div key={c}>{c}</div>)}
              </div>
            )}
            <form onSubmit={disable} className="flex gap-2">
              <label htmlFor="f-code" className="sr-only">Código 2FA o de recuperación</label>
              <input
                id="f-code"
                required
                placeholder="Código 2FA o de recuperación"
                value={form.data.code}
                onChange={(e) => form.setData("code", e.target.value)}
                className="h-9 flex-1 rounded-md border border-input bg-background px-3 font-mono text-sm"
              />
              <button type="submit" disabled={form.processing} className="h-9 rounded-md bg-destructive px-4 text-sm font-medium text-destructive-foreground">
                Desactivar 2FA
              </button>
            </form>
            {(form.errors.code || form.message) && <p role="alert" className="text-xs text-destructive">{form.errors.code || form.message}</p>}
          </>
        ) : (
          <>
            <p className="text-sm text-muted-foreground">Escaneá este código QR con Google Authenticator e ingresá el código generado.</p>
            {qrSVG && <div className="inline-block rounded-lg border border-border bg-white p-3" dangerouslySetInnerHTML={{ __html: qrSVG }} />}
            {secret && <p className="font-mono text-xs text-muted-foreground">Clave manual: {secret}</p>}
            <form onSubmit={enable} className="flex gap-2">
              <label htmlFor="f-code" className="sr-only">Código de 6 dígitos</label>
              <input
                id="f-code"
                required
                placeholder="Código de 6 dígitos"
                value={form.data.code}
                onChange={(e) => form.setData("code", e.target.value)}
                className="h-9 flex-1 rounded-md border border-input bg-background px-3 font-mono text-sm"
              />
              <button type="submit" disabled={form.processing} className="h-9 rounded-md bg-primary px-4 text-sm font-medium text-primary-foreground">
                Activar
              </button>
            </form>
            {(form.errors.code || form.message) && <p role="alert" className="text-xs text-destructive">{form.errors.code || form.message}</p>}
          </>
        )}
      </div>
    </div>
  );
}
`,
	}
	for p, content := range pages {
		if err := writeFile(filepath.FromSlash(p), []byte(content), force); err != nil {
			return err
		}
	}
	return nil
}

func generateReactAdminPage(force bool) error {
	content := `import React from "react";
import { Link } from "@bluebird";

export interface AdminResource {
  name: string;
  label: string;
  count: number;
  href: string;
}

export default function AdminDashboard({ resources = [], twoFactorEnabled = true }: { resources?: AdminResource[]; twoFactorEnabled?: boolean }) {
  return (
    <div className="mx-auto max-w-6xl px-6 py-10 space-y-6">
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">Panel de Administración</h1>
          <p className="text-sm text-muted-foreground">Gestión de recursos y seguridad 2FA.</p>
        </div>
        <div className="flex items-center gap-2">
          <span className="rounded-md border border-border bg-muted px-2.5 py-1 text-xs font-medium">
            2FA: {twoFactorEnabled ? "Activo" : "Pendiente"}
          </span>
          <a href="/admin/2fa" className="rounded-md border border-border px-3 py-1.5 text-sm font-medium hover:bg-accent">
            Configurar 2FA
          </a>
        </div>
      </div>
      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
        {resources.map((r) => (
          <Link key={r.name} href={r.href} className="rounded-xl border border-border bg-card p-5 shadow-xs hover:bg-accent/40 transition-colors">
            <div className="text-sm font-medium text-muted-foreground">{r.label}</div>
            <div className="mt-2 text-3xl font-bold text-foreground">{r.count}</div>
          </Link>
        ))}
      </div>
    </div>
  );
}
`
	return writeFile(filepath.Join("resources", "react", "pages", "Admin", "Dashboard.tsx"), []byte(content), force)
}
