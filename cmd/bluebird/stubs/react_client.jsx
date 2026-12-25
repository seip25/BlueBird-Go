import React, { createContext, useCallback, useContext, useEffect, useLayoutEffect, useState } from "react";

const PageContext = createContext(null);
let currentPage = null;
let setGlobalPage = null;
let pending = null; // the visit in progress
let shownPath = ""; // the address of the page on screen, without #hash
let scrollTarget = null; // position or #id to show after the render

const pathOf = (u) => u.pathname + u.search;

// parseURL returns null for javascript:, data: and other links that are not pages.
function parseURL(url) {
  try {
    const u = new URL(url, window.location.href);
    return u.protocol === "http:" || u.protocol === "https:" ? u : null;
  }
  catch {
    return null;
  }
}

export function getCSRFToken() {
  if (currentPage?.csrf)
    return currentPage.csrf;
  return document.querySelector('meta[name="csrf-token"]')?.getAttribute("content") ?? "";
}

// The server sends errors: [{field, rule, message}]. One message per field.
export function errorMap(errors) {
  const out = Object.create(null);
  if (Array.isArray(errors)) {
    for (const e of errors)
      if (e?.field && !(e.field in out))
        out[e.field] = String(e.message ?? "");
  }
  else if (errors && typeof errors === "object") {
    for (const [k, v] of Object.entries(errors))
      out[k] = String(Array.isArray(v) ? v[0] : v);
  }
  return out;
}

export class HttpError extends Error {
  /** 0 when the server could not be reached. */
  status;
  data;
  errors;
  constructor(message, status, data) {
    super(message);
    this.name = "HttpError";
    this.status = status;
    this.data = data;
    this.errors = errorMap(data?.errors);
  }
}

const offline = {
  es: "No se pudo conectar con el servidor.",
  en: "Could not connect to the server.",
  pt: "Não foi possível conectar ao servidor.",
  fr: "Impossible de contacter le serveur.",
};
const offlineText = () => offline[document.documentElement.lang.slice(0, 2)] ?? offline.en;

const isPlain = (v) => Array.isArray(v) || Object.prototype.toString.call(v) === "[object Object]";
const isFile = (v) => v instanceof Blob || v instanceof FileList || (Array.isArray(v) && v[0] instanceof Blob);

// A form with files is sent as multipart/form-data, the rest as JSON.
function formBody(data) {
  if (!Object.values(data).some(isFile))
    return data;
  const form = new FormData();
  for (const [key, value] of Object.entries(data)) {
    if (value === undefined || value === null)
      continue;
    const list = value instanceof FileList || Array.isArray(value) ? Array.from(value) : [value];
    for (const v of list)
      form.append(key, v instanceof Blob ? v : String(v));
  }
  return form;
}

export async function http(url, options = {}) {
  const method = (options.method || "GET").toUpperCase();
  const headers = new Headers(options.headers);
  if (!headers.has("Accept"))
    headers.set("Accept", "application/json");
  // The token is only for this site: other origins must not receive it.
  const own = parseURL(url)?.origin === window.location.origin;
  if (own && method !== "GET" && method !== "HEAD" && !headers.has("X-CSRF-Token")) {
    headers.set("X-CSRF-Token", getCSRFToken());
  }
  let body = options.body;
  if (isPlain(body)) {
    headers.set("Content-Type", "application/json");
    body = JSON.stringify(body);
  }
  let res;
  let text;
  try {
    res = await fetch(url, { credentials: "same-origin", ...options, method, headers, body });
    text = await res.text();
  }
  catch (err) {
    if (err?.name === "AbortError")
      throw err;
    throw new HttpError(offlineText(), 0, null);
  }
  let data = null;
  try {
    data = text ? JSON.parse(text) : null;
  }
  catch {
    data = text;
  }
  if (!res.ok) {
    throw new HttpError(data?.message || res.statusText || `HTTP ${res.status}`, res.status, data);
  }
  return data;
}

function setMeta(selector, create, attr, value) {
  let el = document.head.querySelector(selector);
  if (!value) {
    el?.remove();
    return;
  }
  if (!el) {
    el = create();
    document.head.appendChild(el);
  }
  el.setAttribute(attr, value);
}

function updateHead(page) {
  const head = page.head ?? {};
  if (head.fullTitle)
    document.title = head.fullTitle;
  if (head.lang)
    document.documentElement.lang = head.lang;
  const meta = (attr, name, value) => setMeta(`meta[${attr}="${name}"]`, () => {
    const el = document.createElement("meta");
    el.setAttribute(attr, name);
    return el;
  }, "content", value);
  meta("name", "description", head.description);
  meta("name", "robots", head.robots);
  meta("name", "csrf-token", page.csrf);
  meta("property", "og:title", head.fullTitle);
  meta("property", "og:description", head.description);
  meta("property", "og:image", head.image);
  setMeta('link[rel="canonical"]', () => {
    const el = document.createElement("link");
    el.rel = "canonical";
    return el;
  }, "href", head.canonical);
}

const saveScroll = () => history.replaceState({ ...history.state, bbScroll: window.scrollY }, "");

function showTarget() {
  if (typeof scrollTarget === "number") {
    window.scrollTo(0, scrollTarget);
  }
  else if (scrollTarget) {
    let id = scrollTarget;
    try {
      id = decodeURIComponent(id);
    }
    catch {
      // not a valid escape: use it as it is
    }
    const el = document.getElementById(id);
    el ? el.scrollIntoView() : window.scrollTo(0, 0);
  }
  scrollTarget = null;
}

async function load(url, options, restore) {
  const target = parseURL(url);
  if (!target) {
    console.error("[bluebird] refused address:", url);
    return;
  }
  if (target.origin !== window.location.origin) {
    window.location.assign(target.href);
    return;
  }
  pending?.abort(); // only the last visit counts
  const mine = (pending = new AbortController());
  const method = (options.method || "GET").toUpperCase();
  const headers = {
    "X-BlueBird-React": "1",
    "X-BlueBird-Version": currentPage?.version || "",
    Accept: "application/json",
  };
  if (method !== "GET")
    headers["X-CSRF-Token"] = getCSRFToken();
  const leave = (to) => {
    if (to === window.location.href)
      window.location.reload(); // assign() would only look for the #hash
    else
      options.replace ? window.location.replace(to) : window.location.assign(to);
  };

  let res;
  let next = null;
  try {
    res = await fetch(target.href, { method, headers, credentials: "same-origin", signal: mine.signal });
    if (res.status !== 409 && res.headers.get("X-BlueBird-React"))
      next = await res.json();
  }
  catch {
    if (mine.signal.aborted)
      return;
    // No connection, or a redirect to another site: the browser handles both.
    if (method === "GET")
      leave(target.href);
    else
      throw new HttpError(offlineText(), 0, null);
    return;
  }
  if (mine.signal.aborted)
    return;
  pending = null;
  if (res.status === 409) {
    const to = parseURL(res.headers.get("X-BlueBird-Location") || target.href);
    if (to)
      leave(to.href);
    return;
  }
  if (!next) {
    leave(res.url || target.href);
    return;
  }

  // The address after the redirects, which may have dropped the #hash.
  const final = new URL(res.url || target.href);
  if (!final.hash)
    final.hash = target.hash;
  // The history keeps no props: they can be private and outlive the logout.
  if (restore === undefined) {
    if (options.replace)
      history.replaceState({ bbScroll: 0 }, "", final.href);
    else {
      saveScroll();
      history.pushState({ bbScroll: 0 }, "", final.href);
    }
  }
  shownPath = pathOf(final);
  updateHead(next);
  scrollTarget = restore ?? (options.scroll === false ? null : final.hash.slice(1) || 0);
  currentPage = next;
  setGlobalPage?.({ ...next });
}

/** Opens a page of the app without reloading. Other sites open normally. */
export function visit(url, options = {}) {
  return load(url, options);
}

export function BlueBirdProvider({ initialPage, resolve, }) {
  const [page, setPage] = useState(initialPage);
  currentPage = page;
  setGlobalPage = setPage;

  useEffect(() => {
    const before = history.scrollRestoration;
    history.scrollRestoration = "manual"; // the page arrives after the browser would scroll
    shownPath = pathOf(window.location);
    if (typeof history.state?.bbScroll === "number")
      window.scrollTo(0, history.state.bbScroll);

    let timer = 0;
    const onScroll = () => {
      window.clearTimeout(timer);
      timer = window.setTimeout(saveScroll, 150);
    };
    const onPop = (e) => {
      window.clearTimeout(timer);
      const y = typeof e.state?.bbScroll === "number" ? e.state.bbScroll : 0;
      if (pathOf(window.location) === shownPath) {
        // Only the #hash changed
        pending?.abort();
        scrollTarget = e.state ? y : window.location.hash.slice(1) || 0;
        showTarget();
        return;
      }
      void load(window.location.href, { replace: true }, y);
    };
    window.addEventListener("scroll", onScroll, { passive: true });
    window.addEventListener("popstate", onPop);
    return () => {
      window.clearTimeout(timer);
      window.removeEventListener("scroll", onScroll);
      window.removeEventListener("popstate", onPop);
      history.scrollRestoration = before;
    };
  }, []);

  useLayoutEffect(showTarget, [page]);

  const Component = resolve(page.component);
  return (<PageContext.Provider value={page}>
   {Component ? <Component {...page.props}/> : <div className="p-8 text-sm text-muted-foreground">Page &ldquo;{page.component}&rdquo; not found.</div>}
  </PageContext.Provider>);
}

export function usePage() {
  const ctx = useContext(PageContext);
  if (!ctx)
    throw new Error("usePage must be used inside BlueBirdProvider");
  return ctx;
}

export function useT(fallbackDict = {}) {
  const page = usePage();
  const dict = page.props?.t || fallbackDict;
  return useCallback((key, fallback) => dict[key] ?? fallback ?? key, [dict]);
}

/**
* State of a form. post/put/patch/delete reject when the server answers with
* an error, after filling `errors` (one per field) and `message` (the general one).
*/
export function useForm(initialValues) {
  const [data, setDataState] = useState(initialValues);
  const [errors, setErrors] = useState({});
  const [message, setMessage] = useState("");
  const [processing, setProcessing] = useState(false);

  const setData = useCallback((key, value) => {
    if (typeof key === "object") {
      setDataState((prev) => ({ ...prev, ...key }));
    }
    else {
      setDataState((prev) => ({ ...prev, [key]: value }));
    }
  }, []);

  const submit = useCallback(async (method, url, opts = {}) => {
    setProcessing(true);
    setErrors({});
    setMessage("");
    let res;
    try {
      // With this header c.Redirect answers {redirect: "/x"}, which visit() opens.
      const own = parseURL(url)?.origin === window.location.origin;
      res = await http(url, { method, headers: own ? { "X-BB-Action": "1" } : {}, body: formBody(data) });
    }
    catch (err) {
      setErrors(err?.errors ?? {});
      setMessage(err?.message ?? "");
      setProcessing(false);
      opts.onError?.(err);
      throw err;
    }
    try {
      const to = res?.redirect;
      if (typeof to === "string" && to)
        await visit(to);
      opts.onSuccess?.(res);
      return res;
    }
    finally {
      setProcessing(false);
    }
  }, [data]);

  return {
    data,
    setData,
    errors,
    setErrors,
    message,
    processing,
    reset: () => {
      setDataState(initialValues);
      setErrors({});
      setMessage("");
    },
    post: (url, opts) => submit("POST", url, opts),
    put: (url, opts) => submit("PUT", url, opts),
    patch: (url, opts) => submit("PATCH", url, opts),
    delete: (url, opts) => submit("DELETE", url, opts),
  };
}

export function Link({ href, replace, onClick, children, ...rest }) {
  const handleClick = (e) => {
    onClick?.(e);
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey)
      return;
    if ((rest.target && rest.target !== "_self") || rest.download !== undefined)
      return;
    const to = parseURL(href);
    if (to?.origin !== window.location.origin)
      return; // the browser opens it
    if (to.hash && pathOf(to) === pathOf(window.location)) {
      saveScroll(); // for Back
      return; // an anchor of this page
    }
    e.preventDefault();
    void visit(href, { replace });
  };
  return (<a href={href} onClick={handleClick} {...rest}>
   {children}
  </a>);
}
