package main

import (
	"fmt"
	"path/filepath"
	"strings"
)

func generateReactAuthPages(force bool) error {
	pages := map[string]string{
		"resources/react/pages/Auth/Login.tsx": `import React from "react";
import { Link, useForm } from "@bluebird";

export default function Login({ next = "/dashboard" }: { next?: string }) {
  const form = useForm({ email: "", password: "", remember: false, next });

  const onSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    await form.post("/login");
  };

  return (
    <div className="mx-auto flex min-h-screen max-w-md items-center px-4">
      <div className="w-full rounded-xl border border-border bg-card p-6 shadow-xs">
        <h1 className="text-xl font-semibold text-foreground">Iniciar sesión</h1>
        <p className="mt-1 text-sm text-muted-foreground">Ingresá tus credenciales para continuar.</p>
        <form onSubmit={onSubmit} className="mt-6 space-y-4">
          <div>
            <label className="block text-sm font-medium text-foreground">Email</label>
            <input
              type="email"
              required
              value={form.data.email}
              onChange={(e) => form.setData("email", e.target.value)}
              className="mt-1 h-9 w-full rounded-md border border-input bg-background px-3 text-sm"
            />
            {form.errors.email && <p className="mt-1 text-xs text-destructive">{form.errors.email}</p>}
          </div>
          <div>
            <label className="block text-sm font-medium text-foreground">Contraseña</label>
            <input
              type="password"
              required
              value={form.data.password}
              onChange={(e) => form.setData("password", e.target.value)}
              className="mt-1 h-9 w-full rounded-md border border-input bg-background px-3 text-sm"
            />
            {form.errors.password && <p className="mt-1 text-xs text-destructive">{form.errors.password}</p>}
          </div>
          <button
            type="submit"
            disabled={form.processing}
            className="h-9 w-full rounded-md bg-primary text-sm font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
          >
            {form.processing ? "Ingresando…" : "Ingresar"}
          </button>
        </form>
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
  const form = useForm({ name: "", email: "", password: "" });

  const onSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    await form.post("/register");
  };

  return (
    <div className="mx-auto flex min-h-screen max-w-md items-center px-4">
      <div className="w-full rounded-xl border border-border bg-card p-6 shadow-xs">
        <h1 className="text-xl font-semibold text-foreground">Crear cuenta</h1>
        <form onSubmit={onSubmit} className="mt-6 space-y-4">
          <div>
            <label className="block text-sm font-medium">Nombre</label>
            <input
              required
              value={form.data.name}
              onChange={(e) => form.setData("name", e.target.value)}
              className="mt-1 h-9 w-full rounded-md border border-input bg-background px-3 text-sm"
            />
            {form.errors.name && <p className="mt-1 text-xs text-destructive">{form.errors.name}</p>}
          </div>
          <div>
            <label className="block text-sm font-medium">Email</label>
            <input
              type="email"
              required
              value={form.data.email}
              onChange={(e) => form.setData("email", e.target.value)}
              className="mt-1 h-9 w-full rounded-md border border-input bg-background px-3 text-sm"
            />
            {form.errors.email && <p className="mt-1 text-xs text-destructive">{form.errors.email}</p>}
          </div>
          <div>
            <label className="block text-sm font-medium">Contraseña</label>
            <input
              type="password"
              required
              value={form.data.password}
              onChange={(e) => form.setData("password", e.target.value)}
              className="mt-1 h-9 w-full rounded-md border border-input bg-background px-3 text-sm"
            />
            {form.errors.password && <p className="mt-1 text-xs text-destructive">{form.errors.password}</p>}
          </div>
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
    await form.post("/two-factor");
  };

  return (
    <div className="mx-auto flex min-h-screen max-w-md items-center px-4">
      <div className="w-full rounded-xl border border-border bg-card p-6 shadow-xs">
        <h1 className="text-xl font-semibold">Verificación 2FA</h1>
        <p className="mt-1 text-sm text-muted-foreground">Ingresá el código de 6 dígitos de Google Authenticator o un código de recuperación.</p>
        <form onSubmit={onSubmit} className="mt-6 space-y-4">
          <input
            autoFocus
            required
            placeholder="000000"
            value={form.data.code}
            onChange={(e) => form.setData("code", e.target.value)}
            className="h-10 w-full rounded-md border border-input bg-background px-3 text-center font-mono text-lg tracking-widest"
          />
          {form.errors.code && <p className="text-xs text-destructive">{form.errors.code}</p>}
          <button type="submit" disabled={form.processing} className="h-9 w-full rounded-md bg-primary text-sm font-medium text-primary-foreground">
            Verificar
          </button>
        </form>
      </div>
    </div>
  );
}
`,
		"resources/react/pages/Auth/Account2FA.tsx": `import React from "react";
import { useForm } from "@bluebird";

export default function Account2FA({ enabled, secret, qrSVG, recoveryCodes }: { enabled: boolean; secret?: string; qrSVG?: string; recoveryCodes?: string[] }) {
  const form = useForm({ code: "" });

  return (
    <div className="mx-auto max-w-xl px-4 py-10">
      <div className="rounded-xl border border-border bg-card p-6 shadow-xs space-y-4">
        <h1 className="text-xl font-semibold">Autenticación en dos pasos (2FA)</h1>
        {enabled ? (
          <>
            <p className="text-sm text-emerald-600 dark:text-emerald-400">2FA está activo con Google Authenticator.</p>
            {recoveryCodes && recoveryCodes.length > 0 && (
              <div className="grid grid-cols-2 gap-2 rounded-lg border border-border bg-muted p-3 font-mono text-xs">
                {recoveryCodes.map((c) => <div key={c}>{c}</div>)}
              </div>
            )}
            <button type="button" onClick={() => form.post("/account/2fa/disable")} className="h-9 rounded-md bg-destructive px-4 text-sm font-medium text-destructive-foreground">
              Desactivar 2FA
            </button>
          </>
        ) : (
          <>
            <p className="text-sm text-muted-foreground">Escaneá este código QR con Google Authenticator e ingresá el código generado.</p>
            {qrSVG && <div className="inline-block rounded-lg border border-border bg-white p-3" dangerouslySetInnerHTML={{ __html: qrSVG }} />}
            {secret && <p className="font-mono text-xs text-muted-foreground">Clave manual: {secret}</p>}
            <form onSubmit={(e) => { e.preventDefault(); void form.post("/account/2fa/enable"); }} className="flex gap-2">
              <input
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

func generateReactCrud(d tplData, force bool) error {
	// Go handler calling c.React(...)
	handlerSrc := fmt.Sprintf(`package handlers

import (
	bluebird "github.com/seip25/bluebird-go"
	"github.com/seip25/bluebird-go/model"
	"github.com/seip25/bluebird-go/render"

	"%s/app/models"
)

func %sIndex(c *bluebird.Ctx) error {
	items, err := model.All[models.%s](c)
	if err != nil {
		return err
	}
	return c.React("%s/Index", bluebird.M{"items": items}, render.Title("%s"))
}

func %sNew(c *bluebird.Ctx) error {
	return c.React("%s/Form", bluebird.M{"item": models.%s{}, "isEdit": false}, render.Title("Nuevo %s"))
}

func %sCreate(c *bluebird.Ctx) error {
	var in models.%s
	if err := c.BindAndValidate(&in); err != nil {
		return err
	}
	if err := model.Create(c, &in); err != nil {
		return err
	}
	return c.OK("Creado", in)
}

func %sEdit(c *bluebird.Ctx) error {
	id, err := c.ParamInt("id")
	if err != nil {
		return err
	}
	item, err := model.Find[models.%s](c, id)
	if err != nil {
		return err
	}
	return c.React("%s/Form", bluebird.M{"item": item, "isEdit": true}, render.Title("Editar %s"))
}

func %sUpdate(c *bluebird.Ctx) error {
	id, err := c.ParamInt("id")
	if err != nil {
		return err
	}
	item, err := model.Find[models.%s](c, id)
	if err != nil {
		return err
	}
	if err := c.BindAndValidate(item); err != nil {
		return err
	}
	if err := model.Update(c, item); err != nil {
		return err
	}
	return c.OK("Actualizado", item)
}

func %sDelete(c *bluebird.Ctx) error {
	id, err := c.ParamInt("id")
	if err != nil {
		return err
	}
	if err := model.DeleteByID[models.%s](c, id); err != nil {
		return err
	}
	return c.OK("Eliminado")
}
`, d.Module, d.Plural, d.Type, d.Plural, d.Plural,
		d.Plural, d.Plural, d.Type, d.Type,
		d.Plural, d.Type,
		d.Plural, d.Type, d.Plural, d.Type,
		d.Plural, d.Type,
		d.Plural, d.Type)

	indexTSX := fmt.Sprintf(`import React from "react";
import { Link, http, visit } from "@bluebird";

export interface %sItem {
  id: number | string;
  name?: string;
  [key: string]: unknown;
}

export default function %sIndex({ items = [] }: { items?: %sItem[] }) {
  const remove = async (id: number | string) => {
    if (!confirm("¿Eliminar este registro?")) return;
    await http("/%s/" + id, { method: "DELETE" });
    await visit("/%s", { replace: true });
  };

  return (
    <div className="mx-auto max-w-5xl px-4 py-8 space-y-6">
      <div className="flex items-center justify-between">
        <h1 className="text-2xl font-semibold tracking-tight">%s</h1>
        <Link href="/%s/new" className="inline-flex h-9 items-center rounded-md bg-primary px-4 text-sm font-medium text-primary-foreground">
          + Nuevo %s
        </Link>
      </div>
      <div className="overflow-x-auto rounded-xl border border-border bg-card">
        <table className="w-full text-left text-sm">
          <thead className="border-b border-border bg-muted/40 text-xs text-muted-foreground">
            <tr>
              <th className="px-4 py-3">ID</th>
              <th className="px-4 py-3">Nombre</th>
              <th className="px-4 py-3 text-right">Acciones</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-border">
            {items.length === 0 ? (
              <tr><td colSpan={3} className="px-4 py-8 text-center text-muted-foreground">Sin registros.</td></tr>
            ) : items.map((item) => (
              <tr key={String(item.id)} className="hover:bg-muted/30">
                <td className="px-4 py-3 font-mono text-xs">{String(item.id)}</td>
                <td className="px-4 py-3 font-medium">{String(item.name ?? "")}</td>
                <td className="px-4 py-3 text-right space-x-2">
                  <Link href={`+"`/%s/${item.id}/edit`"+`} className="text-primary hover:underline">Editar</Link>
                  <button type="button" onClick={() => void remove(item.id)} className="text-destructive hover:underline">Eliminar</button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}
`, d.Type, d.Plural, d.Type, d.Table, d.Table, d.Plural, d.Table, d.Type, d.Table)

	formTSX := fmt.Sprintf(`import React from "react";
import { Link, useForm, visit } from "@bluebird";

export default function %sForm({ item = {}, isEdit = false }: { item?: Record<string, any>; isEdit?: boolean }) {
  const form = useForm({ name: String(item.name ?? "") });

  const onSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (isEdit && item.id) {
      await form.put("/%s/" + item.id);
    } else {
      await form.post("/%s");
    }
    await visit("/%s");
  };

  return (
    <div className="mx-auto max-w-xl px-4 py-8 space-y-6">
      <div className="flex items-center justify-between">
        <h1 className="text-xl font-semibold">{isEdit ? "Editar %s" : "Nuevo %s"}</h1>
        <Link href="/%s" className="text-sm text-muted-foreground hover:text-foreground">← Volver</Link>
      </div>
      <form onSubmit={onSubmit} className="rounded-xl border border-border bg-card p-6 space-y-4">
        <div>
          <label className="block text-sm font-medium">Nombre</label>
          <input
            required
            value={form.data.name}
            onChange={(e) => form.setData("name", e.target.value)}
            className="mt-1 h-9 w-full rounded-md border border-input bg-background px-3 text-sm"
          />
          {form.errors.name && <p className="mt-1 text-xs text-destructive">{form.errors.name}</p>}
        </div>
        <div className="flex justify-end gap-2">
          <Link href="/%s" className="inline-flex h-9 items-center rounded-md border border-border px-4 text-sm">Cancelar</Link>
          <button type="submit" disabled={form.processing} className="h-9 rounded-md bg-primary px-4 text-sm font-medium text-primary-foreground">
            {form.processing ? "Guardando…" : "Guardar"}
          </button>
        </div>
      </form>
    </div>
  );
}
`, d.Plural, d.Table, d.Table, d.Table, d.Type, d.Type, d.Table, d.Table)

	if err := writeFile(filepath.Join("app", "handlers", d.Table+".go"), []byte(handlerSrc), force); err != nil {
		return err
	}
	if err := writeFile(filepath.Join("resources", "react", "pages", d.Plural, "Index.tsx"), []byte(indexTSX), force); err != nil {
		return err
	}
	if err := writeFile(filepath.Join("resources", "react", "pages", d.Plural, "Form.tsx"), []byte(formTSX), force); err != nil {
		return err
	}
	return nil
}

// Helper used by scaffolds to check if --react flag is passed.
func hasFlag(args []string, name string) bool {
	for _, a := range args {
		if a == name || strings.HasPrefix(a, name+"=") {
			return true
		}
	}
	return false
}
