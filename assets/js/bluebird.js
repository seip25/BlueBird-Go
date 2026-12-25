/**
 * BlueBird client runtime (served by the framework at /_bb/bluebird.js).
 *
 *  - SPA navigation with the View Transitions API: links are fetched with
 *    X-BB-Partial and only the [data-bb-outlet] content is swapped when the
 *    layout is the same (the server renders the page without its layout).
 *  - Prefetch on hover, persistent elements (data-persist), islands, event bus, store.
 *  - Declarative forms and actions (data-bb-form, data-action) with CSRF,
 *    validation errors, toasts, redirects and refreshes.
 *  - UI: toast, snackbar, modal, drawer, dropdown, tabs, carousel, DataTable,
 *    command palette, theme toggle, copy, confirm.
 *  - Realtime: bluebird.ws() (reconnect + backoff + queue + rooms) and bluebird.sse().
 */

function bbEscapeHtml(value) {
  if (value === null || value === undefined) return "";
  return String(value)
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

function bbEscapeAttr(value) {
  return bbEscapeHtml(value).replace(/`/g, "&#96;");
}

/** Where a URL leads: "local" (this site), "external" (http/https) or "" (javascript:, data:… or invalid). */
function bbUrlKind(url) {
  try {
    const u = new URL(String(url), location.href);
    if (u.origin === location.origin && /^https?:$/.test(u.protocol)) return "local";
    return /^https?:$/.test(u.protocol) ? "external" : "";
  } catch {
    return "";
  }
}

/** Texts of the interface, by <html lang>. Change them with Object.assign(Bluebird.messages.es, {…}). */
const BB_MESSAGES = {
  es: {
    confirm: "¿Estás seguro?", cancel: "Cancelar", accept: "Aceptar", copied: "Copiado", copyFailed: "No se pudo copiar",
    previous: "Anterior", next: "Siguiente", close: "Cerrar", loadFailed: "No se pudieron cargar los datos.", check: "Revisá los campos marcados.",
    failed: "La solicitud falló", timeout: "El servidor tardó demasiado en responder.", offline: "No hay conexión con el servidor.",
    done: "Listo", error: "Error", mismatch: "Los valores no coinciden", empty: "Sin registros", search: "Buscar", searchHint: "Buscar…",
    edit: "Editar", remove: "Eliminar", actions: "Acciones", removeTitle: "¿Eliminar el registro?", removeText: "Esta acción no se puede deshacer.", removed: "Eliminado",
    palette: "Paleta de comandos", paletteHint: "Buscar páginas o comandos…", paletteKeys: "↑↓ navegar · ↵ abrir", home: "Inicio", noResults: "Sin resultados.", digit: "Dígito",
  },
  en: {
    confirm: "Are you sure?", cancel: "Cancel", accept: "OK", copied: "Copied", copyFailed: "Could not copy",
    previous: "Previous", next: "Next", close: "Close", loadFailed: "The data could not be loaded.", check: "Please check the highlighted fields.",
    failed: "The request failed", timeout: "The server took too long to respond.", offline: "The server cannot be reached.",
    done: "Done", error: "Error", mismatch: "The values do not match", empty: "No records", search: "Search", searchHint: "Search…",
    edit: "Edit", remove: "Delete", actions: "Actions", removeTitle: "Delete this record?", removeText: "This action cannot be undone.", removed: "Deleted",
    palette: "Command palette", paletteHint: "Search pages or commands…", paletteKeys: "↑↓ navigate · ↵ open", home: "Home", noResults: "No results found.", digit: "Digit",
  },
  pt: {
    confirm: "Tem certeza?", cancel: "Cancelar", accept: "OK", copied: "Copiado", copyFailed: "Não foi possível copiar",
    previous: "Anterior", next: "Próximo", close: "Fechar", loadFailed: "Não foi possível carregar os dados.", check: "Verifique os campos marcados.",
    failed: "A solicitação falhou", timeout: "O servidor demorou demais para responder.", offline: "Sem conexão com o servidor.",
    done: "Pronto", error: "Erro", mismatch: "Os valores não coincidem", empty: "Sem registros", search: "Buscar", searchHint: "Buscar…",
    edit: "Editar", remove: "Excluir", actions: "Ações", removeTitle: "Excluir o registro?", removeText: "Esta ação não pode ser desfeita.", removed: "Excluído",
    palette: "Paleta de comandos", paletteHint: "Buscar páginas ou comandos…", paletteKeys: "↑↓ navegar · ↵ abrir", home: "Início", noResults: "Sem resultados.", digit: "Dígito",
  },
  fr: {
    confirm: "Êtes-vous sûr ?", cancel: "Annuler", accept: "OK", copied: "Copié", copyFailed: "Copie impossible",
    previous: "Précédent", next: "Suivant", close: "Fermer", loadFailed: "Impossible de charger les données.", check: "Vérifiez les champs signalés.",
    failed: "La requête a échoué", timeout: "Le serveur met trop de temps à répondre.", offline: "Serveur injoignable.",
    done: "Terminé", error: "Erreur", mismatch: "Les valeurs ne correspondent pas", empty: "Aucun enregistrement", search: "Rechercher", searchHint: "Rechercher…",
    edit: "Modifier", remove: "Supprimer", actions: "Actions", removeTitle: "Supprimer cet enregistrement ?", removeText: "Cette action est irréversible.", removed: "Supprimé",
    palette: "Palette de commandes", paletteHint: "Rechercher des pages ou des commandes…", paletteKeys: "↑↓ naviguer · ↵ ouvrir", home: "Accueil", noResults: "Aucun résultat.", digit: "Chiffre",
  },
};

function bbText(key) {
  const lang = (document.documentElement.lang || "es").toLowerCase().split("-")[0];
  const own = BB_MESSAGES[lang] || BB_MESSAGES.en;
  return own[key] || BB_MESSAGES.en[key] || key;
}

/* ────────────────────────────────────────────────────────────────────────────
 * Router
 * ──────────────────────────────────────────────────────────────────────────── */
(() => {
  if (typeof window === "undefined" || window.Bluebird) return;

  window.__BB_ISLANDS__ = window.__BB_ISLANDS__ || {};
  window.__BB_MOUNT__ = window.__BB_MOUNT__ || null;

  const mountedRoots = new Map();
  const prefetchCache = new Map();
  const prefetchInFlight = new Set();
  const PREFETCH_TTL_MS = 30000;
  const PREFETCH_MAX_ENTRIES = 50;
  const EXCLUDED_PREFIXES = ["/api", "/_bb", "/uploads", "/ws", "/sitemap.xml", "/robots.txt", "/healthz", "/logout"];

  const eventListeners = new Map();
  const storeState = new Map();
  const storeListeners = new Map();
  let navToken = 0;

  function getPrefetched(url) {
    const entry = prefetchCache.get(url);
    if (!entry) return null;
    if (entry.expiry <= Date.now()) {
      prefetchCache.delete(url);
      return null;
    }
    return entry;
  }

  function setPrefetched(url, entry) {
    if (prefetchCache.size >= PREFETCH_MAX_ENTRIES) {
      const oldest = prefetchCache.keys().next().value;
      if (oldest !== undefined) prefetchCache.delete(oldest);
    }
    entry.expiry = Date.now() + PREFETCH_TTL_MS;
    prefetchCache.set(url, entry);
  }

  function currentLayout() {
    return document.body ? document.body.getAttribute("data-layout") || "" : "";
  }

  function routerHeaders(extra) {
    return Object.assign({ "X-BB-Partial": "1", "X-BB-Layout": currentLayout() }, extra || {});
  }

  async function fetchPage(url, full) {
    const headers = full ? { "X-BB-Router": "1" } : routerHeaders();
    if (bbUrlKind(url) !== "local") return { ok: false, url };
    const res = await fetch(url, { headers, credentials: "same-origin" });
    // A redirect to another site must never put its HTML in this page.
    if (res.url && bbUrlKind(res.url) !== "local") return { ok: false, url };
    const type = res.headers.get("content-type") || "";
    if (!type.includes("text/html")) return { ok: false, url };
    let finalUrl = url;
    if (res.redirected && res.url) {
      try {
        const u = new URL(res.url);
        finalUrl = u.pathname + u.search + u.hash;
      } catch {}
    }
    return {
      ok: true,
      status: res.status,
      html: await res.text(),
      partial: res.headers.get("X-BB-Partial") === "1",
      nonce: responseNonce(res),
      url: finalUrl,
      redirected: res.redirected,
    };
  }

  // With a Content-Security-Policy each response has its own nonce, and the page
  // keeps the one it was loaded with: scripts of a swapped page run with the
  // latter, but only when they carry the nonce of their response.
  const pageNonce = (document.currentScript && document.currentScript.nonce) || "";
  let swapNonce = "";

  function responseNonce(res) {
    const m = /'nonce-([^']+)'/.exec(res.headers.get("content-security-policy") || "");
    return m ? m[1] : "";
  }

  const pathOf = (url) => {
    const u = new URL(url, location.href);
    return u.pathname + u.search;
  };
  let shownPath = location.pathname + location.search;

  const Bluebird = {
    version: "0.1.0",
    messages: BB_MESSAGES,

    emit(event, data) {
      const callbacks = eventListeners.get(event);
      if (!callbacks) return;
      for (const cb of callbacks) {
        try {
          cb(data);
        } catch (err) {
          console.error(`[bluebird] listener for "${event}" failed:`, err);
        }
      }
    },

    on(event, callback) {
      if (!eventListeners.has(event)) eventListeners.set(event, new Set());
      eventListeners.get(event).add(callback);
      return () => eventListeners.get(event)?.delete(callback);
    },

    off(event, callback) {
      eventListeners.get(event)?.delete(callback);
    },

    store(key, value) {
      if (arguments.length > 1) {
        storeState.set(key, value);
        const listeners = storeListeners.get(key);
        if (listeners) {
          for (const cb of listeners) {
            try {
              cb(value);
            } catch (err) {
              console.error(`[bluebird] store listener for "${key}" failed:`, err);
            }
          }
        }
      }
      return storeState.get(key);
    },

    subscribe(key, callback) {
      if (!storeListeners.has(key)) storeListeners.set(key, new Set());
      storeListeners.get(key).add(callback);
      return () => storeListeners.get(key)?.delete(callback);
    },

    clearPrefetch() {
      prefetchCache.clear();
    },

    /** Runs callback on the first load and after every SPA navigation. */
    onPageLoad(callback) {
      if (typeof callback !== "function") return () => {};
      const handler = (e) => callback(e.detail || { url: location.href, initial: false });
      window.addEventListener("bb:page-load", handler);
      if (document.readyState !== "loading") {
        try {
          callback({ url: location.href, initial: true });
        } catch (err) {
          console.error("[bluebird] onPageLoad:", err);
        }
      }
      return () => window.removeEventListener("bb:page-load", handler);
    },

    hydrate(container = document) {
      for (const el of container.querySelectorAll("[data-island]")) {
        if (el.__bb_mounted__) continue;
        const name = el.getAttribute("data-island");
        let props = {};
        try {
          const raw = el.getAttribute("data-props");
          if (raw) props = JSON.parse(raw);
        } catch (err) {
          console.warn(`[bluebird] invalid props for island "${name}":`, err);
        }
        const component = window.__BB_ISLANDS__[name];
        if (component && typeof window.__BB_MOUNT__ === "function") {
          try {
            const unmount = window.__BB_MOUNT__(el, component, props);
            el.__bb_mounted__ = true;
            mountedRoots.set(el, { unmount, persist: el.getAttribute("data-persist") === "true", name });
          } catch (err) {
            console.error(`[bluebird] island "${name}" failed:`, err);
          }
        }
      }
    },

    unmountNonPersistent(container = document) {
      for (const [el, item] of mountedRoots.entries()) {
        if (item.persist) continue;
        if (container !== document && !container.contains(el)) continue;
        try {
          if (typeof item.unmount === "function") item.unmount();
        } catch {}
        el.__bb_mounted__ = false;
        mountedRoots.delete(el);
      }
    },

    /** Loads url and swaps only its outlet content into target. */
    async renderPartial(url, target, options = {}) {
      const targetEl = typeof target === "string" ? document.querySelector(target) : target;
      if (!targetEl) return false;
      try {
        const page = await fetchPage(url);
        if (!page.ok) return false;
        swapNonce = page.nonce;
        let fragment = page.html;
        try {
          const parsed = new DOMParser().parseFromString(page.html, "text/html");
          const outlet = parsed.querySelector("[data-bb-outlet]");
          if (outlet) fragment = outlet.innerHTML;
        } catch {}
        const apply = async () => {
          Bluebird.unmountNonPersistent(targetEl);
          if (options.pushUrl) {
            history.pushState({ bb: true }, "", url);
            shownPath = pathOf(url);
          }
          targetEl.innerHTML = fragment;
          await executeScripts(targetEl);
          Bluebird.hydrate(targetEl);
          window.dispatchEvent(new CustomEvent("bb:partial-load", { detail: { url, target: targetEl } }));
        };
        if (options.transition && document.startViewTransition) await document.startViewTransition(apply).finished;
        else await apply();
        return true;
      } catch {
        return false;
      }
    },

    /**
     * SPA navigation. options: { replace, scroll, restoreScroll, full }
     * full: true asks for the whole page (layout included): used after forms
     * and actions, so the navbar reflects login/logout and other changes.
     */
    async navigate(url, options = {}) {
      const kind = bbUrlKind(url);
      if (kind !== "local") {
        if (kind === "external") location.href = url;
        else console.error("[bluebird] navigation refused:", url); // javascript:, data:…
        return;
      }
      const token = ++navToken;
      document.documentElement.setAttribute("data-bb-loading", "");
      try {
        let page = options.full ? null : getPrefetched(url);
        if (page && page.layout === currentLayout()) {
          prefetchCache.delete(url);
        } else {
          page = await fetchPage(url, options.full);
        }
        if (token !== navToken) return; // a newer navigation started
        if (!page.ok) {
          location.href = url;
          return;
        }
        const nextDoc = new DOMParser().parseFromString(page.html, "text/html");
        swapNonce = page.nonce || "";
        const run = () => swapDocument(nextDoc, page.url || url, page.partial, options);
        if (document.startViewTransition && !matchMedia("(prefers-reduced-motion: reduce)").matches) {
          const transition = document.startViewTransition(run);
          transition.ready.catch(() => {}); // skipped (hidden tab, another navigation)
          await transition.updateCallbackDone; // an error of the swap is not hidden
          await transition.finished.catch(() => {});
        } else {
          await run();
        }
      } catch (err) {
        console.error("[bluebird] navigation failed, falling back to a full load:", err);
        location.href = url;
      } finally {
        if (token === navToken) document.documentElement.removeAttribute("data-bb-loading");
      }
    },

    /** Reloads the current page (whole layout) through the router, keeping the scroll. */
    reload() {
      Bluebird.clearPrefetch();
      return Bluebird.navigate(location.pathname + location.search, { replace: true, scroll: false, full: true });
    },
  };

  function saveScroll() {
    try {
      history.replaceState(Object.assign({}, history.state || {}, { bb: true, bbScroll: window.scrollY }), "");
    } catch {}
  }

  async function swapDocument(nextDoc, url, partial, options) {
    window.dispatchEvent(new CustomEvent("bb:before-swap", { detail: { url } }));
    // Before the swap: the scripts of the new page read location.
    if (options.replace) history.replaceState({ bb: true }, "", url);
    else history.pushState({ bb: true }, "", url);
    shownPath = pathOf(url);
    const notices = Array.from(document.body.querySelectorAll(":scope > .bb-toast-container, :scope > #bb-snackbar"));
    const persisted = new Map();
    document.querySelectorAll('[data-persist="true"]').forEach((el, i) => {
      persisted.set(el.getAttribute("data-island") || el.getAttribute("data-bb-client") || el.id || `persist-${i}`, el);
    });
    Bluebird.unmountNonPersistent();
    if (nextDoc.title) document.title = nextDoc.title;
    await updateHeadTags(nextDoc);

    const currentOutlet = document.querySelector("[data-bb-outlet]");
    const nextOutlet = nextDoc.querySelector("[data-bb-outlet]");
    const sameLayout = currentLayout() !== "" && currentLayout() === (nextDoc.body.getAttribute("data-layout") || "");

    if (currentOutlet && nextOutlet && (partial || (sameLayout && !options.full))) {
      currentOutlet.innerHTML = nextOutlet.innerHTML;
      // Persisted elements of the outlet keep their DOM state.
      currentOutlet.querySelectorAll('[data-persist="true"]').forEach((el, i) => {
        const key = el.getAttribute("data-island") || el.getAttribute("data-bb-client") || el.id || `persist-${i}`;
        const keep = persisted.get(key);
        if (keep && keep !== el) el.replaceWith(keep);
      });
      // Navbar/sidebar outside the outlet: refresh the "active" link state.
      document.querySelectorAll("a[href]").forEach((a) => {
        if (currentOutlet.contains(a)) return;
        const href = a.getAttribute("href");
        if (!href || href.startsWith("#")) return;
        try {
          const u = new URL(href, location.href);
          const target = new URL(url, location.href);
          if (u.origin !== target.origin) return;
          if (u.pathname === target.pathname) a.setAttribute("aria-current", "page");
          else if (a.getAttribute("aria-current") === "page") a.removeAttribute("aria-current");
        } catch {}
      });
      await executeScripts(currentOutlet);
      Bluebird.hydrate(currentOutlet);
    } else {
      for (const attr of Array.from(document.body.attributes)) document.body.removeAttribute(attr.name);
      for (const attr of Array.from(nextDoc.body.attributes)) document.body.setAttribute(attr.name, attr.value);
      document.body.innerHTML = nextDoc.body.innerHTML;
      notices.forEach((el) => document.body.appendChild(el)); // a toast survives the redirect that follows it
      for (const [key, el] of persisted.entries()) {
        const sel = `[data-persist="true"][data-island="${CSS.escape(key)}"], [data-persist="true"][data-bb-client="${CSS.escape(key)}"], [data-persist="true"]#${CSS.escape(key)}`;
        const placeholder = document.querySelector(sel);
        if (placeholder && placeholder !== el) placeholder.replaceWith(el);
      }
      await executeScripts(document.body);
      Bluebird.hydrate();
    }

    const anchor = hashTarget(url);
    if (typeof options.restoreScroll === "number") window.scrollTo(0, options.restoreScroll);
    else if (anchor) anchor.scrollIntoView();
    else if (options.scroll !== false) window.scrollTo(0, 0);
    const focusTarget = document.querySelector("[data-bb-outlet] [autofocus]");
    if (focusTarget) focusTarget.focus();

    const detail = { url, initial: false };
    window.dispatchEvent(new CustomEvent("bb:navigate", { detail }));
    window.dispatchEvent(new CustomEvent("bb:page-load", { detail }));
    document.dispatchEvent(new CustomEvent("bb:page-load", { detail }));
    Bluebird.emit("page-load", detail);
  }

  function hashTarget(url) {
    try {
      const id = decodeURIComponent(new URL(url, location.href).hash.slice(1));
      return id ? document.getElementById(id) : null;
    } catch {
      return null; // invalid % sequence
    }
  }

  function cloneScript(old) {
    const s = document.createElement("script");
    for (const attr of Array.from(old.attributes)) if (attr.name !== "nonce") s.setAttribute(attr.name, attr.value);
    const trusted = old.nonce && old.nonce === swapNonce;
    if (pageNonce && trusted) s.nonce = pageNonce;
    s.textContent = old.textContent;
    // 'strict-dynamic' trusts every script that this file inserts: without this
    // check a script injected in the page would run, which the policy forbids.
    s.blocked = Boolean(pageNonce && swapNonce && !trusted);
    return s;
  }

  // External scripts are awaited so the next inline script can use them.
  function runScript(script, insert) {
    const type = (script.getAttribute("type") || "").toLowerCase();
    const executable = !type || type === "module" || type.includes("javascript");
    if (executable && script.blocked) {
      console.error("[bluebird] script without nonce refused:", script.getAttribute("src") || script.textContent.slice(0, 60));
      return Promise.resolve();
    }
    if (!script.hasAttribute("src") || !executable) {
      insert(script);
      return Promise.resolve();
    }
    return new Promise((resolve) => {
      script.async = false;
      script.addEventListener("load", resolve, { once: true });
      script.addEventListener("error", resolve, { once: true });
      insert(script);
    });
  }

  async function executeScripts(container) {
    for (const old of Array.from(container.querySelectorAll("script"))) {
      if (old.getAttribute("data-persist") === "true") continue;
      const src = old.getAttribute("src") || "";
      if (src.includes("/_bb/bluebird.js") || src.includes("/_bb/tailwind.js")) continue;
      if (!old.parentNode) continue;
      await runScript(cloneScript(old), (el) => old.parentNode && old.parentNode.replaceChild(el, old));
    }
  }

  async function updateHeadTags(nextDoc) {
    document.head.querySelectorAll("meta[name], meta[property]").forEach((el) => el.remove());
    nextDoc.head.querySelectorAll("meta[name], meta[property]").forEach((el) => document.head.appendChild(document.importNode(el, true)));

    // Page assets (render.Style / Script / JSONLD / data-bb-head): identical
    // tags are kept (no re-download), the rest is swapped.
    const nextTags = Array.from(nextDoc.head.querySelectorAll("[data-bb-head]"));
    const key = (el) => el.outerHTML.replace(/\snonce="[^"]*"/, ""); // it changes with every response
    const nextKeys = new Set(nextTags.map(key));
    const keep = new Set();
    document.head.querySelectorAll("[data-bb-head]").forEach((el) => {
      if (nextKeys.has(key(el))) keep.add(key(el));
      else el.remove();
    });
    const pending = [];
    nextTags.forEach((el) => {
      if (keep.has(key(el))) return;
      if (el.tagName === "SCRIPT") pending.push(el);
      else document.head.appendChild(document.importNode(el, true));
    });

    const lang = nextDoc.documentElement.getAttribute("lang");
    if (lang) document.documentElement.setAttribute("lang", lang);

    for (const rel of ["canonical", "icon"]) {
      const next = nextDoc.head.querySelector(`link[rel='${rel}']`);
      const cur = document.head.querySelector(`link[rel='${rel}']`);
      if (next) {
        if (cur) cur.setAttribute("href", next.getAttribute("href") || "");
        else document.head.appendChild(document.importNode(next, true));
      } else if (cur && rel === "canonical") cur.remove();
    }
    for (const el of pending) await runScript(cloneScript(el), (s) => document.head.appendChild(s));
  }

  function isInternalLink(a) {
    if (!a || a.tagName !== "A") return false;
    if (a.target && a.target !== "_self") return false;
    if (a.hasAttribute("download") || a.getAttribute("rel") === "external") return false;
    if (a.hasAttribute("data-no-router") || a.hasAttribute("data-action")) return false;
    if (a.closest("[data-no-router]")) return false;
    const href = a.getAttribute("href");
    if (!href || href.startsWith("#") || /^(javascript|mailto|tel|sms|data):/i.test(href)) return false;
    try {
      const url = new URL(a.href, location.href);
      if (url.origin !== location.origin) return false;
      const p = url.pathname.toLowerCase();
      if (EXCLUDED_PREFIXES.some((x) => p === x || p.startsWith(x + "/") || p.startsWith(x + "."))) return false;
      const last = p.split("/").pop();
      if (last.includes(".") && !last.endsWith(".html")) return false; // files
      return true;
    } catch {
      return false;
    }
  }

  function canPrefetch(a) {
    if (!isInternalLink(a)) return false;
    if (a.hasAttribute("data-no-prefetch") || a.getAttribute("data-prefetch") === "false") return false;
    if (a.hasAttribute("data-partial-target")) return false;
    if (navigator.connection && navigator.connection.saveData) return false;
    return true;
  }

  function initLinks() {
    document.addEventListener("click", (e) => {
      if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
      const a = e.target.closest("a");
      if (!a || !isInternalLink(a)) return;

      const partialTarget = a.getAttribute("data-partial-target");
      if (partialTarget) {
        e.preventDefault();
        Bluebird.renderPartial(a.href, partialTarget, {
          transition: a.getAttribute("data-transition") === "true",
          pushUrl: a.getAttribute("data-push-url") === "true",
        });
        return;
      }
      const next = new URL(a.href, location.href);
      if (next.hash && next.pathname === location.pathname && next.search === location.search) return; // in-page anchor
      e.preventDefault();
      if (next.href === location.href) return;
      saveScroll();
      Bluebird.navigate(next.pathname + next.search + next.hash);
    });

    let hoverTimer = null;
    document.addEventListener(
      "mouseover",
      (e) => {
        const a = e.target.closest("a");
        if (!a || !canPrefetch(a)) return;
        clearTimeout(hoverTimer);
        hoverTimer = setTimeout(() => {
          const url = new URL(a.href, location.href);
          const key = url.pathname + url.search;
          if (getPrefetched(key) || prefetchInFlight.has(key)) return;
          prefetchInFlight.add(key);
          const layout = currentLayout();
          fetch(key, { headers: routerHeaders({ "X-BB-Prefetch": "1" }), credentials: "same-origin" })
            .then(async (r) => {
              // Never cache redirects (auth → /login) or errors.
              if (!r.ok || r.redirected || !(r.headers.get("content-type") || "").includes("text/html")) return;
              setPrefetched(key, { ok: true, html: await r.text(), partial: r.headers.get("X-BB-Partial") === "1", nonce: responseNonce(r), url: key, layout });
            })
            .catch(() => {})
            .finally(() => prefetchInFlight.delete(key));
        }, 65);
      },
      { passive: true }
    );

    if ("scrollRestoration" in history) history.scrollRestoration = "manual";
    window.addEventListener("popstate", (e) => {
      const y = e.state && typeof e.state.bbScroll === "number" ? e.state.bbScroll : 0;
      if (location.pathname + location.search === shownPath) {
        // Only the #anchor changed: the page is already here.
        const anchor = !e.state && hashTarget(location.href);
        if (anchor) anchor.scrollIntoView();
        else window.scrollTo(0, y);
        return;
      }
      Bluebird.navigate(location.pathname + location.search + location.hash, { replace: true, restoreScroll: y });
    });
    window.addEventListener("beforeunload", saveScroll);
    // Back and forward change the URL before popstate: the position is saved
    // while scrolling, not when leaving.
    let scrollTimer = null;
    window.addEventListener(
      "scroll",
      () => {
        clearTimeout(scrollTimer);
        scrollTimer = setTimeout(() => {
          if (!document.documentElement.hasAttribute("data-bb-loading") && location.pathname + location.search === shownPath) saveScroll();
        }, 200);
      },
      { passive: true }
    );
  }

  const $ = (sel, ctx = document) => ctx.querySelector(sel);
  const $$ = (sel, ctx = document) => Array.from(ctx.querySelectorAll(sel));
  function delegate(selector, type, handler) {
    const listener = (e) => {
      const match = e.target.closest && e.target.closest(selector);
      if (match) handler(e, match);
    };
    document.addEventListener(type, listener);
    return () => document.removeEventListener(type, listener);
  }

  Bluebird.$ = $;
  Bluebird.$$ = $$;
  Bluebird.delegate = delegate;
  window.Bluebird = Bluebird;

  function initDesktopHeartbeat() {
    // Desktop mode: the app exits when no window keeps this stream open.
    if (!document.querySelector('meta[name="bb-desktop"]') || window.__bbDesktop || !window.EventSource) return;
    window.__bbDesktop = true;
    let es = null;
    const connect = () => {
      es = new EventSource("/_bb/desktop/alive");
      es.onerror = () => {
        es.close();
        setTimeout(connect, 1000);
      };
    };
    connect();
  }

  function initialLoad() {
    try {
      history.replaceState(Object.assign({}, history.state || {}, { bb: true }), "");
    } catch {}
    initLinks();
    Bluebird.hydrate();
    initDesktopHeartbeat();
    const detail = { url: location.href, initial: true };
    window.dispatchEvent(new CustomEvent("bb:page-load", { detail }));
    document.dispatchEvent(new CustomEvent("bb:page-load", { detail }));
    Bluebird.emit("page-load", detail);
  }

  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", initialLoad);
  else initialLoad();
})();

/* ────────────────────────────────────────────────────────────────────────────
 * UI components: bb("toast", {...}), bb("snackbar", {...}), bb("drawer", ...)
 * ──────────────────────────────────────────────────────────────────────────── */
function bb(component, options) {
  if (typeof component === "object") {
    options = component;
    component = "snackbar";
  }
  options = options || {};

  if (component === "toast") {
    const position = options.position || "bottom-right";
    const pos = {
      "bottom-right": "bottom-4 right-4 items-end",
      "bottom-left": "bottom-4 left-4 items-start",
      "top-right": "top-4 right-4 items-end",
      "top-left": "top-4 left-4 items-start",
      "top-center": "top-4 left-1/2 -translate-x-1/2 items-center",
      "bottom-center": "bottom-4 left-1/2 -translate-x-1/2 items-center",
    };
    let container = document.querySelector(`.bb-toast-container[data-pos="${position}"]`);
    if (!container) {
      container = document.createElement("div");
      container.className = `bb-toast-container fixed z-[9999] flex flex-col gap-3 p-4 pointer-events-none max-w-sm w-full ${pos[position] || pos["bottom-right"]}`;
      container.setAttribute("data-pos", position);
      container.setAttribute("aria-live", "polite");
      document.body.appendChild(container);
    }
    const themes = {
      success: ["bg-emerald-50/95 dark:bg-emerald-950/90 border-emerald-200 dark:border-emerald-800 text-emerald-900 dark:text-emerald-100", '<span class="text-emerald-500 font-bold">✓</span>'],
      error: ["bg-red-50/95 dark:bg-red-950/90 border-red-200 dark:border-red-800 text-red-900 dark:text-red-100", '<span class="text-red-500 font-bold">✕</span>'],
      warning: ["bg-amber-50/95 dark:bg-amber-950/90 border-amber-200 dark:border-amber-800 text-amber-900 dark:text-amber-100", '<span class="text-amber-500 font-bold">⚠</span>'],
      info: ["bg-white/95 dark:bg-slate-900/95 border-slate-200 dark:border-slate-800 text-slate-800 dark:text-slate-100", '<span class="text-blue-500 font-bold">ℹ</span>'],
    };
    themes.danger = themes.error;
    const [classes, icon] = themes[options.type] || themes.info;
    const el = document.createElement("div");
    el.setAttribute("role", options.type === "error" || options.type === "danger" ? "alert" : "status");
    el.className = `pointer-events-auto flex items-start justify-between gap-3 w-full p-4 rounded-2xl shadow-lg border backdrop-blur-md transition-all duration-300 ${classes}`;
    const title = options.title ? `<div class="font-bold text-sm leading-tight">${bbEscapeHtml(options.title)}</div>` : "";
    const desc = options.description ? `<div class="text-xs opacity-90 mt-0.5">${bbEscapeHtml(options.description)}</div>` : "";
    el.innerHTML = `<div class="flex items-start gap-2.5"><div class="text-base leading-none mt-0.5">${icon}</div><div class="flex-1">${title}${desc}</div></div>
      <button type="button" class="text-slate-400 hover:text-slate-600 dark:hover:text-slate-200 text-base leading-none p-1 cursor-pointer" aria-label="${bbEscapeAttr(bbText("close"))}">&times;</button>`;
    el.querySelector("button").addEventListener("click", () => bbDismissToast(el));
    container.appendChild(el);
    const duration = options.duration !== undefined ? options.duration : 4000;
    if (duration > 0) {
      let timer = setTimeout(() => bbDismissToast(el), duration);
      el.addEventListener("mouseenter", () => clearTimeout(timer));
      el.addEventListener("mouseleave", () => (timer = setTimeout(() => bbDismissToast(el), 1500)));
    }
    return el;
  }

  if (component === "snackbar") {
    let el = document.getElementById("bb-snackbar");
    if (!el) {
      el = document.createElement("div");
      el.id = "bb-snackbar";
      el.setAttribute("role", "status");
      el.setAttribute("aria-live", "polite");
      document.body.appendChild(el);
    }
    const t = options.type;
    const bg = t === "error" || t === "danger" ? "bg-red-600 text-white" : t === "success" ? "bg-emerald-600 text-white" : t === "warning" ? "bg-amber-600 text-white" : "bg-slate-900 text-white dark:bg-white dark:text-slate-900";
    el.className = `fixed bottom-6 left-1/2 -translate-x-1/2 z-[9999] px-5 py-3 rounded-full shadow-2xl font-semibold text-sm flex items-center gap-3 transition-all duration-300 opacity-100 ${bg}`;
    el.textContent = options.message || "";
    if (options.action && options.action.label) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "underline underline-offset-2 font-bold";
      btn.textContent = options.action.label;
      btn.addEventListener("click", () => {
        try {
          options.action.onClick && options.action.onClick();
        } finally {
          el.className = "fixed opacity-0 pointer-events-none";
        }
      });
      el.appendChild(btn);
    }
    if (el.timeoutId) clearTimeout(el.timeoutId);
    el.timeoutId = setTimeout(() => {
      el.className = "fixed bottom-6 left-1/2 -translate-x-1/2 z-[9999] opacity-0 pointer-events-none transition-all duration-300";
    }, options.duration || 3000);
    return el;
  }

  if (component === "tab") {
    const target = options.id && document.getElementById(options.id);
    if (!target) return;
    const tabs = target.closest(".tabs");
    if (!tabs) return;
    tabs.querySelectorAll(".tab-content").forEach((c) => {
      c.classList.remove("active", "block");
      c.classList.add("hidden");
    });
    tabs.querySelectorAll(".tab-trigger").forEach((t) => {
      t.classList.remove("active", "border-blue-600", "text-blue-600");
      t.classList.add("border-transparent");
      t.setAttribute("aria-selected", "false");
    });
    target.classList.remove("hidden");
    target.classList.add("active", "block");
    const trigger = Array.from(tabs.querySelectorAll(".tab-trigger")).find((t) => t.getAttribute("data-tab-target") === options.id || t.getAttribute("href") === `#${options.id}`);
    if (trigger) {
      trigger.classList.add("active", "border-blue-600", "text-blue-600");
      trigger.classList.remove("border-transparent");
      trigger.setAttribute("aria-selected", "true");
    }
    return;
  }

  if (component === "command") {
    const action = options.action || "toggle";
    let backdrop = document.querySelector(".bb-command-backdrop");
    if (!backdrop) backdrop = bbCreateCommandPalette();
    const isOpen = backdrop.classList.contains("open");
    if (action === "open" || (action === "toggle" && !isOpen)) {
      bbFillCommands(backdrop);
      backdrop.classList.add("open");
      backdrop.classList.remove("hidden");
      const input = backdrop.querySelector(".command-input");
      input.value = "";
      setTimeout(() => input.focus(), 30);
    } else if (action === "close" || (action === "toggle" && isOpen)) {
      backdrop.classList.remove("open");
      backdrop.classList.add("hidden");
    }
    return;
  }

  if (component === "drawer") {
    const id = String(options.id || "").replace(/^#/, "");
    const el = id && document.getElementById(id);
    if (!el) return;
    return bbDrawer(el, options.action || "toggle", options);
  }

  if (component === "modal") {
    const el = typeof options.id === "string" ? document.querySelector(options.id.startsWith("#") ? options.id : "#" + options.id) : options.el;
    if (!el || typeof el.showModal !== "function") return;
    if (options.action === "close") el.close();
    else el.showModal();
    return el;
  }

  if (component === "confirm") return bbConfirm(options);

  if (component === "carousel") {
    if (options.el) return bbInitCarousel(options.el, options);
    return Array.from(document.querySelectorAll(options.selector || "[data-carousel], .carousel")).map((c) => bbInitCarousel(c, options));
  }

  if (component === "datatable" || component === "table") {
    return new BBDataTable(options.container || options.id || "datatable", options);
  }
}

function bbDismissToast(el) {
  if (!el || el.isDismissing) return;
  el.isDismissing = true;
  el.style.opacity = "0";
  el.style.transform = "translateY(-8px) scale(0.96)";
  setTimeout(() => el.remove(), 200);
}

/** Promise-based confirm dialog: await bbConfirm({ title, description, confirmText, danger }) */
function bbConfirm(opts) {
  opts = typeof opts === "string" ? { title: opts } : opts || {};
  return new Promise((resolve) => {
    const dialog = document.createElement("dialog");
    dialog.className = "m-auto w-[min(92vw,26rem)] rounded-2xl border border-slate-200 bg-white p-6 text-slate-900 shadow-2xl backdrop:bg-slate-950/50 backdrop:backdrop-blur-sm dark:border-slate-800 dark:bg-slate-900 dark:text-slate-100";
    const okClass = opts.danger ? "bg-red-600 hover:bg-red-700" : "bg-blue-600 hover:bg-blue-700";
    dialog.innerHTML = `<h2 class="text-lg font-semibold">${bbEscapeHtml(opts.title || bbText("confirm"))}</h2>
      ${opts.description ? `<p class="mt-2 text-sm text-slate-500 dark:text-slate-400">${bbEscapeHtml(opts.description)}</p>` : ""}
      <div class="mt-6 flex justify-end gap-2">
        <button type="button" data-v="0" class="rounded-xl border border-slate-300 px-4 py-2 text-sm font-semibold hover:bg-slate-50 dark:border-slate-700 dark:hover:bg-slate-800">${bbEscapeHtml(opts.cancelText || bbText("cancel"))}</button>
        <button type="button" data-v="1" class="rounded-xl px-4 py-2 text-sm font-semibold text-white ${okClass}">${bbEscapeHtml(opts.confirmText || bbText("accept"))}</button>
      </div>`;
    let done = false;
    const finish = (v) => {
      if (done) return;
      done = true;
      dialog.close();
      dialog.remove();
      resolve(v);
    };
    dialog.addEventListener("click", (e) => {
      const b = e.target.closest("button[data-v]");
      if (b) finish(b.getAttribute("data-v") === "1");
      else if (e.target === dialog) finish(false);
    });
    dialog.addEventListener("cancel", (e) => {
      e.preventDefault();
      finish(false);
    });
    dialog.addEventListener("close", () => finish(false)); // closed by other means
    document.body.appendChild(dialog);
    dialog.showModal();
    dialog.querySelector('button[data-v="1"]').focus();
  });
}

function bbCreateCommandPalette() {
  const backdrop = document.createElement("div");
  backdrop.className = "bb-command-backdrop hidden fixed inset-0 z-[9998] bg-black/50 backdrop-blur-sm flex items-start justify-center pt-[12vh] p-4";
  backdrop.innerHTML = `<div class="bg-popover text-popover-foreground border border-border rounded-xl shadow-2xl max-w-xl w-full overflow-hidden" role="dialog" aria-modal="true" aria-label="${bbEscapeAttr(bbText("palette"))}">
      <div class="flex items-center gap-3 px-4 py-3 border-b border-border">
        <svg class="h-4 w-4 text-muted-foreground shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="11" cy="11" r="8"/><path d="m21 21-4.3-4.3"/></svg>
        <input type="text" class="command-input flex-1 bg-transparent text-sm text-foreground placeholder:text-muted-foreground focus:outline-none" placeholder="${bbEscapeAttr(bbText("paletteHint"))}" aria-label="${bbEscapeAttr(bbText("search"))}" />
        <kbd class="px-1.5 py-0.5 text-[10px] font-mono font-medium rounded border border-border bg-muted text-muted-foreground">ESC</kbd>
      </div>
      <div class="command-list max-h-80 overflow-y-auto p-1.5 space-y-0.5"></div>
      <div class="flex items-center justify-between border-t border-border bg-muted/40 px-3.5 py-2 text-[11px] text-muted-foreground">
        <span class="command-hint">${bbEscapeHtml(bbText("paletteKeys"))}</span>
        <span>Ctrl+K / ⌘K</span>
      </div>
    </div>`;
  document.body.appendChild(backdrop);

  const visibleItems = () => Array.from(backdrop.querySelectorAll(".command-item")).filter((i) => i.style.display !== "none");
  const setActive = (idx) => {
    const items = visibleItems();
    items.forEach((el, i) => {
      const on = i === idx;
      el.dataset.active = on ? "1" : "0";
      el.classList.toggle("bg-accent", on);
      el.classList.toggle("text-accent-foreground", on);
      if (on) el.scrollIntoView({ block: "nearest" });
    });
  };
  const activate = (item) => {
    bb("command", { action: "close" });
    const idx = Number(item.getAttribute("data-idx"));
    const entry = backdrop._bbItems && backdrop._bbItems[idx];
    if (entry && typeof entry.action === "function") {
      entry.action();
      return;
    }
    const href = item.getAttribute("data-href");
    if (href) Bluebird.navigate(href);
  };

  backdrop.addEventListener("click", (e) => {
    if (e.target === backdrop) bb("command", { action: "close" });
    const item = e.target.closest(".command-item");
    if (item) activate(item);
  });
  const input = backdrop.querySelector(".command-input");
  input.addEventListener("input", () => {
    const q = input.value.toLowerCase().trim();
    let shown = 0;
    backdrop.querySelectorAll(".command-item").forEach((i) => {
      const match = i.textContent.toLowerCase().includes(q);
      i.style.display = match ? "flex" : "none";
      if (match) shown++;
    });
    const emptyEl = backdrop.querySelector(".command-empty");
    if (emptyEl) emptyEl.classList.toggle("hidden", shown > 0);
    setActive(0);
  });
  input.addEventListener("keydown", (e) => {
    const items = visibleItems();
    if (!items.length) return;
    const cur = Math.max(0, items.findIndex((i) => i.dataset.active === "1"));
    if (e.key === "ArrowDown") {
      e.preventDefault();
      setActive((cur + 1) % items.length);
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      setActive((cur - 1 + items.length) % items.length);
    } else if (e.key === "Enter") {
      e.preventDefault();
      activate(items[cur] || items[0]);
    }
  });
  return backdrop;
}

/** Items: Bluebird.commands = [{label, href, shortcut, action}] plus every a[data-command] of the page. */
function bbFillCommands(backdrop) {
  const dialog = backdrop.querySelector("[role=dialog]");
  if (dialog) dialog.setAttribute("aria-label", bbText("palette"));
  const input = backdrop.querySelector(".command-input");
  if (input) {
    input.placeholder = bbText("paletteHint");
    input.setAttribute("aria-label", bbText("search"));
  }
  const hint = backdrop.querySelector(".command-hint");
  if (hint) hint.textContent = bbText("paletteKeys");
  const list = backdrop.querySelector(".command-list");
  const items = (window.Bluebird.commands || []).slice();
  document.querySelectorAll("a[data-command]").forEach((a) => items.push({ label: a.getAttribute("data-command") || a.textContent.trim(), href: a.getAttribute("href") }));
  if (!items.length) items.push({ label: bbText("home"), href: "/" });
  const seen = new Set();
  const filtered = items.filter((i) => {
    const key = i.href || i.label;
    if (!key || seen.has(key)) return false;
    seen.add(key);
    return true;
  });
  backdrop._bbItems = filtered;
  list.innerHTML =
    filtered
      .map(
        (i, idx) =>
          `<div class="command-item flex items-center justify-between px-3 py-2 rounded-lg text-sm font-medium text-foreground hover:bg-accent hover:text-accent-foreground cursor-pointer transition-colors ${idx === 0 ? "bg-accent text-accent-foreground" : ""}" data-idx="${idx}" data-active="${idx === 0 ? "1" : "0"}" data-href="${bbEscapeAttr(i.href || "")}"><span>${bbEscapeHtml(i.label)}</span><kbd class="text-[11px] font-mono text-muted-foreground">${bbEscapeHtml(i.shortcut || "↵")}</kbd></div>`
      )
      .join("") +
    `<div class="command-empty hidden px-3 py-6 text-center text-sm text-muted-foreground">${bbEscapeHtml(bbText("noResults"))}</div>`;
}

/* Drawer ───────────────────────────────────────────────────────────────────
 *   <button data-drawer="#menu">Menu</button>
 *   <aside id="menu" data-drawer-panel data-orientation="left" data-size="18rem">…<button data-drawer-close>×</button></aside>
 */
const BB_DRAWER_SIDES = { left: "left", start: "left", right: "right", end: "right", top: "top", up: "top", bottom: "bottom", down: "bottom" };

function bbDrawerSide(el, options) {
  const raw = String((options && (options.orientation || options.side)) || el.getAttribute("data-orientation") || el.getAttribute("data-side") || "right").toLowerCase();
  return BB_DRAWER_SIDES[raw] || "right";
}

function bbDrawerHidden(side) {
  return { left: "translateX(-100%)", right: "translateX(100%)", top: "translateY(-100%)", bottom: "translateY(100%)" }[side];
}

function bbPrepareDrawer(el, side) {
  if (el._bbDrawerSide === side) return;
  el._bbDrawerSide = side;
  el.removeAttribute("hidden");
  el.classList.add("drawer");
  const size = el.getAttribute("data-size");
  const horizontal = side === "left" || side === "right";
  Object.assign(el.style, {
    position: "fixed",
    zIndex: "9999",
    top: side === "bottom" ? "auto" : "0",
    bottom: side === "top" ? "auto" : "0",
    left: side === "right" ? "auto" : "0",
    right: side === "left" ? "auto" : "0",
    width: horizontal ? size || "20rem" : "100%",
    maxWidth: horizontal ? "85vw" : "100%",
    height: horizontal ? "100%" : size || "auto",
    maxHeight: horizontal ? "100%" : "85vh",
    overflowY: "auto",
    transition: "transform 0.3s cubic-bezier(0.4, 0, 0.2, 1)",
    boxShadow: "0 0 24px rgba(0, 0, 0, 0.15)",
  });
  el.setAttribute("role", el.getAttribute("role") || "dialog");
  el.setAttribute("aria-modal", "true");
  if (!el.classList.contains("open")) {
    el.style.transform = bbDrawerHidden(side);
    el.setAttribute("aria-hidden", "true");
    el.inert = true;
  }
}

function bbDrawer(el, action = "toggle", options = {}) {
  const id = el.id;
  const side = bbDrawerSide(el, options);
  bbPrepareDrawer(el, side);
  let overlay = el._bbOverlay && el._bbOverlay.isConnected ? el._bbOverlay : null;
  if (!overlay) {
    overlay = document.createElement("div");
    overlay.className = "drawer-backdrop fixed inset-0 z-[9998] bg-slate-950/50 backdrop-blur-sm transition-opacity duration-300 opacity-0 pointer-events-none";
    if (id) overlay.setAttribute("data-for", id);
    document.body.appendChild(overlay);
    overlay.addEventListener("click", () => bbDrawer(el, "close"));
  }
  el._bbOverlay = overlay;
  const triggers = id ? document.querySelectorAll(`[data-drawer="#${CSS.escape(id)}"], [data-drawer="${CSS.escape(id)}"]`) : [];
  const isOpen = el.classList.contains("open");
  const open = action === "open" || (action === "toggle" && !isOpen);
  if (open && !isOpen) {
    el._bbReturnFocus = document.activeElement;
    el.classList.add("open");
    el.style.transform = "none";
    el.inert = false;
    el.setAttribute("aria-hidden", "false");
    overlay.classList.add("opacity-100", "pointer-events-auto");
    overlay.classList.remove("opacity-0", "pointer-events-none");
    document.body.style.overflow = "hidden";
    triggers.forEach((t) => t.setAttribute("aria-expanded", "true"));
    const focusable = el.querySelector("[autofocus], a[href], button:not([disabled]), input:not([disabled]), select, textarea");
    if (focusable) setTimeout(() => focusable.focus(), 50);
    el.dispatchEvent(new CustomEvent("bb:drawer-open", { bubbles: true }));
  } else if (!open && isOpen) {
    el.classList.remove("open");
    el.style.transform = bbDrawerHidden(side);
    el.setAttribute("aria-hidden", "true");
    el.inert = true;
    overlay.classList.remove("opacity-100", "pointer-events-auto");
    overlay.classList.add("opacity-0", "pointer-events-none");
    if (!document.querySelector(".drawer.open")) document.body.style.overflow = "";
    triggers.forEach((t) => t.setAttribute("aria-expanded", "false"));
    if (el._bbReturnFocus && el._bbReturnFocus.isConnected) el._bbReturnFocus.focus();
    el.dispatchEvent(new CustomEvent("bb:drawer-close", { bubbles: true }));
  }
  return el;
}

/* Declarative utilities ─────────────────────────────────────────────────────
 *   data-dropdown="#menu"           toggle a menu (closes on outside click / Esc)
 *   data-toggle-class="a b" [data-toggle-target="#el"]
 *   data-toggle-hidden="#panel"     show / hide an element
 *   data-remove ["#el"]             remove an element (default closest [data-removable])
 *   data-password-toggle="#input"   show / hide a password
 *   data-tab-target="panelId"       tabs (.tabs > .tab-trigger + .tab-content)
 *   data-scroll="#id"               smooth scroll (empty = top)
 *   data-autosubmit[="ms"]          submit the form on change / after typing
 *   form[data-navigate]             GET form → SPA navigation with the query string
 *   data-char-count="#counter"      "n / maxlength" counter
 *   data-filter="#list"             filter list items by text
 *   <time data-local-time datetime="…" data-format="date|time|datetime|relative">
 *   data-copy="text | #selector"    copy to clipboard
 *   data-confirm="¿Seguro?"         confirm before links / buttons / forms
 *   data-modal-target="#dialog"     open a <dialog>; data-close-modal closes it
 *   data-toggle="theme"             dark / light theme
 *   data-toggle="command"           command palette (Ctrl+K)
 */
function bbTargets(value, fallback) {
  if (typeof value === "string" && value.trim()) return Array.from(document.querySelectorAll(value));
  return fallback ? [fallback] : [];
}

function bbCloseDropdowns(except) {
  document.querySelectorAll("[data-dropdown][aria-expanded='true']").forEach((trigger) => {
    if (trigger === except) return;
    trigger.setAttribute("aria-expanded", "false");
    bbTargets(trigger.getAttribute("data-dropdown")).forEach((menu) => {
      menu.hidden = true;
      menu.classList.add("hidden");
    });
  });
}

async function bbCopyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    const area = document.createElement("textarea");
    area.value = text;
    area.setAttribute("readonly", "");
    area.style.position = "fixed";
    area.style.opacity = "0";
    document.body.appendChild(area);
    area.select();
    let ok = false;
    try {
      ok = document.execCommand("copy");
    } catch {}
    area.remove();
    return ok;
  }
}

function bbUpdateCharCount(field) {
  const counter = document.querySelector(field.getAttribute("data-char-count"));
  if (!counter) return;
  const max = field.getAttribute("maxlength");
  counter.textContent = max ? `${field.value.length} / ${max}` : String(field.value.length);
  counter.classList.toggle("text-red-500", !!max && field.value.length >= Number(max));
}

function bbApplyFilter(input) {
  const term = input.value.trim().toLowerCase();
  bbTargets(input.getAttribute("data-filter")).forEach((list) => {
    const items = list.querySelectorAll("[data-filter-item]").length ? list.querySelectorAll("[data-filter-item]") : list.children;
    let visible = 0;
    Array.from(items).forEach((item) => {
      if (item.hasAttribute("data-filter-empty")) return;
      const match = !term || item.textContent.toLowerCase().includes(term);
      item.hidden = !match;
      if (match) visible++;
    });
    const empty = list.querySelector("[data-filter-empty]");
    if (empty) empty.hidden = visible > 0;
  });
}

function bbFormatTime(el) {
  const raw = el.getAttribute("datetime") || el.getAttribute("data-local-time") || el.textContent;
  const date = new Date(raw);
  if (!raw || isNaN(date.getTime())) return;
  const lang = document.documentElement.lang || undefined;
  const format = el.getAttribute("data-format") || "datetime";
  if (format === "relative") {
    const diff = (date.getTime() - Date.now()) / 1000;
    const units = [["year", 31536000], ["month", 2592000], ["week", 604800], ["day", 86400], ["hour", 3600], ["minute", 60], ["second", 1]];
    const [unit, secs] = units.find(([, s]) => Math.abs(diff) >= s) || ["second", 1];
    try {
      el.textContent = new Intl.RelativeTimeFormat(lang, { numeric: "auto" }).format(Math.round(diff / secs), unit);
    } catch {
      el.textContent = date.toLocaleString(lang);
    }
  } else {
    const opts = format === "date" ? { dateStyle: "medium" } : format === "time" ? { timeStyle: "short" } : { dateStyle: "medium", timeStyle: "short" };
    try {
      el.textContent = new Intl.DateTimeFormat(lang, opts).format(date);
    } catch {
      el.textContent = date.toLocaleString(lang);
    }
  }
  if (!el.title) el.title = date.toISOString();
}

function bbInitUtilities(root = document) {
  root.querySelectorAll("[data-char-count]").forEach(bbUpdateCharCount);
  root.querySelectorAll("time[data-local-time], [data-local-time]").forEach(bbFormatTime);
  root.querySelectorAll("[data-filter]").forEach((input) => input.value && bbApplyFilter(input));
  root.querySelectorAll("[data-drawer-panel]").forEach((panel) => bbPrepareDrawer(panel, bbDrawerSide(panel)));
}

function bbToggleTheme() {
  const html = document.documentElement;
  const next = html.classList.contains("dark") ? "light" : "dark";
  html.classList.toggle("dark", next === "dark");
  html.setAttribute("data-theme", next);
  try {
    localStorage.setItem("bb-theme", next);
  } catch {}
  window.Bluebird && Bluebird.emit("theme", next);
}

if (typeof window !== "undefined" && !window.__BB_UTILS_BOUND__) {
  window.__BB_UTILS_BOUND__ = true;

  // Capture phase: data-confirm runs before the router and the actions.
  document.addEventListener(
    "click",
    (e) => {
      const el = e.target.closest && e.target.closest("[data-confirm]:not(form)");
      if (!el || el._bbConfirmed) {
        if (el) el._bbConfirmed = false;
        return;
      }
      e.preventDefault();
      e.stopImmediatePropagation();
      bbConfirm({ title: el.getAttribute("data-confirm") || bbText("confirm"), danger: el.hasAttribute("data-danger"), confirmText: el.getAttribute("data-confirm-text") || undefined }).then((ok) => {
        if (!ok) return;
        el._bbConfirmed = true;
        el.click();
      });
    },
    true
  );

  document.addEventListener("click", (e) => {
    if (e.button !== 0) return;
    const t = e.target;
    if (!t.closest) return;

    const drawerTrigger = t.closest("[data-drawer]:not([data-drawer-panel])");
    if (drawerTrigger) {
      e.preventDefault();
      const sel = drawerTrigger.getAttribute("data-drawer");
      const panel = document.querySelector(sel.startsWith("#") ? sel : `#${CSS.escape(sel)}`);
      if (panel) bbDrawer(panel, drawerTrigger.getAttribute("data-drawer-action") || "toggle");
      return;
    }
    const drawerClose = t.closest("[data-drawer-close]");
    if (drawerClose) {
      const panel = drawerClose.closest(".drawer") || document.querySelector(drawerClose.getAttribute("data-drawer-close"));
      if (panel) {
        e.preventDefault();
        bbDrawer(panel, "close");
      }
      return;
    }
    const drawerLink = t.closest(".drawer.open a[href]:not([href^='#'])");
    if (drawerLink && !drawerLink.hasAttribute("data-keep-open")) bbDrawer(drawerLink.closest(".drawer"), "close");

    const dropdownTrigger = t.closest("[data-dropdown]");
    if (dropdownTrigger) {
      e.preventDefault();
      const open = dropdownTrigger.getAttribute("aria-expanded") !== "true";
      bbCloseDropdowns(dropdownTrigger);
      dropdownTrigger.setAttribute("aria-expanded", String(open));
      bbTargets(dropdownTrigger.getAttribute("data-dropdown")).forEach((menu) => {
        menu.hidden = !open;
        menu.classList.toggle("hidden", !open);
      });
      return;
    }
    if (!t.closest("[data-dropdown-menu], [data-dropdown-keep]")) bbCloseDropdowns(null);

    const classToggler = t.closest("[data-toggle-class]");
    if (classToggler) {
      const classes = classToggler.getAttribute("data-toggle-class").split(/\s+/).filter(Boolean);
      bbTargets(classToggler.getAttribute("data-toggle-target"), classToggler).forEach((el) => classes.forEach((c) => el.classList.toggle(c)));
      if (classToggler.tagName === "A") e.preventDefault();
      return;
    }

    const toggler = t.closest("[data-toggle-hidden]");
    if (toggler) {
      e.preventDefault();
      document.querySelectorAll(toggler.getAttribute("data-toggle-hidden")).forEach((target) => {
        const isHidden = target.hidden || target.classList.contains("hidden");
        target.hidden = !isHidden;
        target.classList.toggle("hidden", !isHidden);
        toggler.setAttribute("aria-expanded", String(isHidden));
      });
      return;
    }

    const remover = t.closest("[data-remove]");
    if (remover) {
      e.preventDefault();
      bbTargets(remover.getAttribute("data-remove"), remover.closest("[data-removable]") || remover.parentElement).forEach((el) => {
        el.style.transition = "opacity 200ms ease";
        el.style.opacity = "0";
        setTimeout(() => el.remove(), 200);
      });
      return;
    }

    const pwd = t.closest("[data-password-toggle]");
    if (pwd) {
      e.preventDefault();
      bbTargets(pwd.getAttribute("data-password-toggle")).forEach((input) => {
        const show = input.type === "password";
        input.type = show ? "text" : "password";
        pwd.setAttribute("aria-pressed", String(show));
        const label = pwd.getAttribute(show ? "data-hide-text" : "data-show-text");
        if (label) pwd.textContent = label;
      });
      return;
    }

    const tab = t.closest("[data-tab-target]");
    if (tab) {
      e.preventDefault();
      bb("tab", { id: tab.getAttribute("data-tab-target").replace(/^#/, "") });
      return;
    }

    const scroller = t.closest("[data-scroll]");
    if (scroller) {
      e.preventDefault();
      const sel = scroller.getAttribute("data-scroll");
      const el = sel ? document.querySelector(sel) : null;
      if (el) el.scrollIntoView({ behavior: "smooth", block: "start" });
      else window.scrollTo({ top: 0, behavior: "smooth" });
      return;
    }

    const copy = t.closest("[data-copy]");
    if (copy) {
      e.preventDefault();
      const attr = copy.getAttribute("data-copy");
      let text = attr;
      if (attr && (attr.startsWith("#") || attr.startsWith("."))) {
        let el = null;
        try {
          el = document.querySelector(attr);
        } catch {} // a text such as "#1: done", not a selector
        if (el) text = el.value !== undefined ? el.value : el.innerText || el.textContent;
      }
      if (text) {
        bbCopyText(text.trim()).then((ok) => {
          if (copy.hasAttribute("data-copy-silent")) return;
          bb("snackbar", { message: ok ? copy.getAttribute("data-copy-message") || bbText("copied") : bbText("copyFailed"), type: ok ? "success" : "error", duration: 2000 });
        });
      }
      return;
    }

    const modalTrigger = t.closest("[data-modal-target]");
    if (modalTrigger) {
      e.preventDefault();
      const dialog = document.querySelector(modalTrigger.getAttribute("data-modal-target"));
      if (dialog && typeof dialog.showModal === "function") dialog.showModal();
      return;
    }
    const closeModal = t.closest("[data-close-modal]");
    if (closeModal) {
      e.preventDefault();
      const dialog = closeModal.closest("dialog") || document.querySelector(closeModal.getAttribute("data-close-modal"));
      if (dialog && typeof dialog.close === "function") dialog.close();
      return;
    }
    if (t.tagName === "DIALOG" && t.hasAttribute("data-bb-modal")) t.close(); // click on the backdrop

    // Buttons with an inline onclick already did it, unless a strict
    // Content-Security-Policy blocked it (then onclick is null).
    const back = t.closest("[data-back], [data-reload-page]");
    if (back && !back.onclick) {
      back.hasAttribute("data-back") ? history.back() : location.reload();
      return;
    }
    if (t.closest('[data-toggle="command"]')) {
      e.preventDefault();
      bb("command", { action: "toggle" });
      return;
    }
    const theme = t.closest('[data-toggle="theme"]');
    if (theme) {
      e.preventDefault();
      bbToggleTheme();
    }
  });

  document.addEventListener("keydown", (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k" && (window.Bluebird.commands || document.querySelector("a[data-command]"))) {
      e.preventDefault();
      bb("command", { action: "toggle" });
      return;
    }
    if (e.key !== "Escape") return;
    bbCloseDropdowns(null);
    bb("command", { action: "close" });
    document.querySelectorAll(".drawer.open").forEach((d) => bbDrawer(d, "close"));
  });

  document.addEventListener("input", (e) => {
    const el = e.target;
    if (!el || !el.hasAttribute) return;
    if (el.hasAttribute("data-char-count")) bbUpdateCharCount(el);
    if (el.hasAttribute("data-filter")) bbApplyFilter(el);
    const form = el.form;
    const auto = el.hasAttribute("data-autosubmit") ? el : form && form.hasAttribute("data-autosubmit") ? form : null;
    if (auto && form && /^(text|search|email|number|tel|url)$/.test(el.type || "")) {
      const delay = Number(auto.getAttribute("data-autosubmit")) || 400;
      clearTimeout(form._bbAutoTimer);
      form._bbAutoTimer = setTimeout(() => form.requestSubmit(), delay);
    }
  });

  document.addEventListener("change", (e) => {
    const el = e.target;
    const form = el && el.form;
    if (!form) return;
    if (/^(text|search|email|number|tel|url|password)$/.test(el.type || "") || el.tagName === "TEXTAREA") return;
    if (el.hasAttribute("data-autosubmit") || form.hasAttribute("data-autosubmit")) form.requestSubmit();
  });

  document.addEventListener("submit", (e) => {
    const form = e.target;
    if (e.defaultPrevented || !form.hasAttribute || !form.hasAttribute("data-navigate") || form.hasAttribute("data-bb-form")) return;
    e.preventDefault();
    const params = new URLSearchParams();
    for (const [k, v] of new FormData(form).entries()) if (v !== "" && typeof v === "string") params.append(k, v);
    const base = form.getAttribute("action") || location.pathname;
    const url = params.toString() ? `${base}?${params}` : base;
    Bluebird.navigate(url, { scroll: form.getAttribute("data-scroll-top") !== "false" });
  });

  window.addEventListener("bb:before-swap", () => {
    bbCloseDropdowns(null);
    document.querySelectorAll(".drawer.open").forEach((d) => bbDrawer(d, "close"));
    document.querySelectorAll(".drawer-backdrop[data-for]").forEach((b) => {
      if (!document.getElementById(b.getAttribute("data-for"))) b.remove();
    });
    document.body.style.overflow = "";
  });
  window.addEventListener("bb:page-load", () => bbInitUtilities());
  window.addEventListener("bb:partial-load", (e) => bbInitUtilities((e.detail && e.detail.target) || document));
}

/* Carousel ──────────────────────────────────────────────────────────────────
 *   <div data-carousel data-carousel-autoplay="4000" class="h-72">
 *     <div data-carousel-slide>…</div><div data-carousel-slide class="md:basis-1/2">…</div>
 *   </div>
 * Track, arrows and dots are created automatically (scroll-snap, swipe, keyboard).
 */
function bbCarouselOption(el, opts, name, fallback) {
  if (opts && opts[name] !== undefined) return opts[name];
  const camel = "carousel" + name.charAt(0).toUpperCase() + name.slice(1);
  if (el.dataset[camel] !== undefined) return el.dataset[camel];
  if (el.dataset[name] !== undefined) return el.dataset[name];
  return fallback;
}

function bbPrepareCarousel(el) {
  el.classList.add("carousel", "relative", "overflow-hidden");
  let track = el.querySelector(".carousel-track, [data-carousel-track]");
  const slides = Array.from(el.querySelectorAll("[data-carousel-slide]"));
  if (!track && slides.length) {
    track = document.createElement("div");
    track.className = "carousel-track h-full";
    slides[0].parentNode.insertBefore(track, slides[0]);
    slides.forEach((s) => track.appendChild(s));
  }
  if (!track) return null;
  Object.assign(track.style, { display: "flex", overflowX: "auto", scrollSnapType: "x mandatory", scrollbarWidth: "none", height: "100%" });
  slides.forEach((s) => {
    s.classList.add("carousel-item", "shrink-0");
    s.style.scrollSnapAlign = "start";
    if (!/(^|\s)(basis-|w-)/.test(s.className)) s.classList.add("basis-full");
  });
  const arrow = "absolute top-1/2 -translate-y-1/2 z-10 w-10 h-10 rounded-full bg-white/80 dark:bg-slate-900/80 shadow-md backdrop-blur flex items-center justify-center text-xl font-bold cursor-pointer hover:bg-white dark:hover:bg-slate-800 disabled:opacity-40 transition";
  if (String(bbCarouselOption(el, {}, "arrows", "true")) !== "false" && !el.querySelector(".carousel-prev")) {
    el.insertAdjacentHTML("beforeend", `<button type="button" class="carousel-prev ${arrow} left-3" aria-label="${bbEscapeAttr(bbText("previous"))}">&lsaquo;</button><button type="button" class="carousel-next ${arrow} right-3" aria-label="${bbEscapeAttr(bbText("next"))}">&rsaquo;</button>`);
  }
  if (String(bbCarouselOption(el, {}, "indicators", "true")) !== "false" && !el.querySelector(".carousel-indicators")) {
    el.insertAdjacentHTML("beforeend", '<div class="carousel-indicators absolute bottom-3 inset-x-0 z-10 flex justify-center gap-2"></div>');
  }
  return track;
}

function bbInitCarousel(el, opts = {}) {
  if (el._bbCarousel) return el._bbCarousel;
  const track = bbPrepareCarousel(el);
  if (!track) return null;
  const items = Array.from(track.querySelectorAll(".carousel-item, [data-carousel-slide]"));
  if (!items.length) return null;
  const autoplay = Number(bbCarouselOption(el, opts, "autoplay", 0)) || 0;
  const loop = String(bbCarouselOption(el, opts, "loop", "true")) !== "false";
  const reduce = matchMedia("(prefers-reduced-motion: reduce)").matches;
  const prev = el.querySelector(".carousel-prev");
  const next = el.querySelector(".carousel-next");
  const indicators = el.querySelector(".carousel-indicators");
  let current = 0;
  let timer = null;
  let paused = false;
  el.setAttribute("role", "region");
  el.setAttribute("aria-roledescription", "carousel");
  if (!el.hasAttribute("tabindex")) el.setAttribute("tabindex", "0");
  items.forEach((it, i) => {
    it.setAttribute("role", "group");
    it.setAttribute("aria-roledescription", "slide");
    it.setAttribute("aria-label", `${i + 1} / ${items.length}`);
  });
  const dots = [];
  if (indicators) {
    indicators.innerHTML = "";
    items.forEach((_, i) => {
      const d = document.createElement("button");
      d.type = "button";
      d.className = "carousel-dot w-2.5 h-2.5 rounded-full bg-white/60 transition-all cursor-pointer";
      d.setAttribute("aria-label", `Slide ${i + 1}`);
      d.addEventListener("click", () => go(i));
      indicators.appendChild(d);
      dots.push(d);
    });
  }
  function paint() {
    dots.forEach((d, i) => {
      const active = i === current;
      d.classList.toggle("bg-blue-600", active);
      d.classList.toggle("w-6", active);
      d.classList.toggle("bg-white/60", !active);
      d.setAttribute("aria-current", active ? "true" : "false");
    });
    if (!loop) {
      if (prev) prev.disabled = current === 0;
      if (next) next.disabled = current >= items.length - 1;
    }
  }
  function go(i) {
    i = loop ? (i + items.length) % items.length : Math.max(0, Math.min(i, items.length - 1));
    current = i;
    track.scrollTo({ left: items[i].offsetLeft - track.offsetLeft, behavior: reduce ? "auto" : "smooth" });
    paint();
  }
  let raf = 0;
  track.addEventListener(
    "scroll",
    () => {
      cancelAnimationFrame(raf);
      raf = requestAnimationFrame(() => {
        const left = track.scrollLeft + track.offsetLeft;
        let best = 0;
        let dist = Infinity;
        items.forEach((it, i) => {
          const d = Math.abs(it.offsetLeft - left);
          if (d < dist) {
            dist = d;
            best = i;
          }
        });
        if (best !== current) {
          current = best;
          paint();
        }
      });
    },
    { passive: true }
  );
  if (prev) prev.addEventListener("click", () => (go(current - 1), restart()));
  if (next) next.addEventListener("click", () => (go(current + 1), restart()));
  el.addEventListener("keydown", (e) => {
    if (e.key === "ArrowLeft") (e.preventDefault(), go(current - 1), restart());
    if (e.key === "ArrowRight") (e.preventDefault(), go(current + 1), restart());
  });
  function stop() {
    if (timer) clearInterval(timer);
    timer = null;
  }
  function start() {
    stop();
    if (!autoplay || reduce || items.length < 2) return;
    timer = setInterval(() => {
      if (!el.isConnected) return stop();
      if (!paused && !document.hidden) go(current + 1);
    }, Math.max(1500, autoplay));
  }
  function restart() {
    if (timer) start();
  }
  el.addEventListener("mouseenter", () => (paused = true));
  el.addEventListener("mouseleave", () => (paused = false));
  el.addEventListener("focusin", () => (paused = true));
  el.addEventListener("focusout", () => (paused = false));
  paint();
  start();
  el._bbCarousel = { go, next: () => go(current + 1), prev: () => go(current - 1), start, stop, get index() { return current; }, get length() { return items.length; } };
  return el._bbCarousel;
}

/* Declarative components ({{ datatable }} / {{ carousel }}) ─────────────────── */
function bbResolveFn(value) {
  if (typeof value === "function") return value;
  if (typeof value !== "string" || !value) return null;
  return value.split(".").reduce((o, k) => (o ? o[k] : undefined), window) || null;
}

function bbInitDataTable(el) {
  if (el._bbDatatable) return el._bbDatatable;
  const cfgEl = document.getElementById(`${el.id}-config`);
  let cfg = {};
  try {
    cfg = cfgEl ? JSON.parse(cfgEl.textContent || "{}") : {};
  } catch (err) {
    console.error("[bluebird] invalid datatable config", el.id, err);
    return null;
  }
  const options = Object.assign({}, cfg);
  delete options.url;
  delete options.dataKey;
  ["edit", "delete"].forEach((k) => {
    if (options[k]) options[k] = bbResolveFn(options[k]);
  });
  const build = (rows) => {
    options.data = Array.isArray(rows) ? rows : [];
    el._bbDatatable = new BBDataTable(el, options);
    el.dispatchEvent(new CustomEvent("bb:datatable-ready", { detail: el._bbDatatable, bubbles: true }));
    return el._bbDatatable;
  };
  if (cfg.url) {
    el._bbDatatable = true;
    Http(cfg.url)
      .then((res) => {
        const rows = cfg.dataKey ? cfg.dataKey.split(".").reduce((o, k) => (o ? o[k] : undefined), res) : res;
        build(Array.isArray(rows) ? rows : res && Array.isArray(res.data) ? res.data : []);
      })
      .catch((err) => {
        el._bbDatatable = null;
        el.innerHTML = `<p class="p-6 text-center text-sm text-red-500">${bbEscapeHtml(bbText("loadFailed"))}</p>`;
        console.error("[bluebird] datatable", err);
      });
    return null;
  }
  return build(cfg.data || []);
}

function bbInitOTP(wrap) {
  if (wrap._bbOtp) return;
  wrap._bbOtp = true;
  const hidden = wrap.querySelector("input");
  const len = Math.max(1, parseInt(wrap.getAttribute("data-bb-otp") || "6", 10) || 6);
  if (!hidden) return;
  hidden.type = "hidden";
  const boxWrap = document.createElement("div");
  boxWrap.className = "flex items-center justify-center gap-2";
  const boxes = [];
  const sync = () => {
    hidden.value = boxes.map((b) => b.value).join("");
  };
  for (let i = 0; i < len; i++) {
    const inp = document.createElement("input");
    inp.type = "text";
    inp.inputMode = "numeric";
    inp.maxLength = i === 0 ? len : 1; // the phone fills the whole code in the first box
    inp.setAttribute("aria-label", `${bbText("digit")} ${i + 1} / ${len}`);
    inp.autocomplete = i === 0 ? "one-time-code" : "off";
    inp.className = "h-12 w-11 rounded-xl border border-slate-300 bg-white text-center font-mono text-xl font-bold text-slate-900 shadow-sm focus:border-blue-500 focus:outline-none focus:ring-2 focus:ring-blue-500/20 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-100";
    if (hidden.value && hidden.value[i]) inp.value = hidden.value[i];
    inp.addEventListener("input", () => {
      const digits = inp.value.replace(/\D/g, "");
      if (digits.length > 1) {
        inp.value = "";
        digits.split("").slice(0, len - i).forEach((d, k) => { if (boxes[i + k]) boxes[i + k].value = d; });
        const next = Math.min(len - 1, i + digits.length);
        boxes[next] && boxes[next].focus();
      } else {
        inp.value = digits;
        if (digits && boxes[i + 1]) boxes[i + 1].focus();
      }
      sync();
    });
    inp.addEventListener("keydown", (e) => {
      if (e.key === "Backspace" && !inp.value && boxes[i - 1]) {
        boxes[i - 1].value = "";
        boxes[i - 1].focus();
        sync();
      }
    });
    inp.addEventListener("paste", (e) => {
      const text = (e.clipboardData || window.clipboardData).getData("text").replace(/\D/g, "");
      if (!text) return;
      e.preventDefault();
      text.split("").slice(0, len).forEach((d, k) => { if (boxes[k]) boxes[k].value = d; });
      const next = Math.min(len - 1, text.length);
      boxes[next] && boxes[next].focus();
      sync();
    });
    boxes.push(inp);
    boxWrap.appendChild(inp);
  }
  hidden.insertAdjacentElement("afterend", boxWrap);
}

function bbInitComponents(root = document) {
  root.querySelectorAll("[data-carousel]").forEach((el) => bbInitCarousel(el));
  root.querySelectorAll("[data-bb-datatable]").forEach((el) => bbInitDataTable(el));
  root.querySelectorAll("[data-bb-otp]").forEach((el) => bbInitOTP(el));
  root.querySelectorAll("[data-bb-toast]").forEach((el) => {
    const opts = {
      title: el.getAttribute("data-title") || "",
      description: el.getAttribute("data-description") || "",
      type: el.getAttribute("data-type") || "info",
    };
    if (el.hasAttribute("data-position")) opts.position = el.getAttribute("data-position");
    if (el.hasAttribute("data-duration")) opts.duration = Number(el.getAttribute("data-duration")) || 4000;
    el.remove();
    bb("toast", opts);
  });
}

if (typeof window !== "undefined") {
  window.bbInitComponents = bbInitComponents;
  window.addEventListener("bb:page-load", () => bbInitComponents());
  window.addEventListener("bb:partial-load", (e) => bbInitComponents((e.detail && e.detail.target) || document));
}

/* Declarative forms & actions ───────────────────────────────────────────────
 *   <form action="/login" method="post" data-bb-form data-redirect="/dashboard">
 *     {{ .CSRF }} <input name="email" required> <div data-message hidden></div>
 *     <button type="submit">Ingresar</button>
 *   </form>
 *   <button data-action="/api/items/3" data-method="DELETE" data-confirm="¿Eliminar?" data-toast data-refresh="#items">Eliminar</button>
 *
 * Flow: HTML5 validation → buttons disabled with spinner → Http() with CSRF →
 * feedback (data-toast / data-snackbar / [data-message]), field errors (422
 * {errors:[{field,message}]}) → data-redirect / data-reset / data-reload /
 * data-target swap / data-refresh / data-callback. JSON {redirect: "/x"} also redirects.
 */
const BB_SPINNER =
  '<svg class="bb-spinner animate-spin -ml-0.5 mr-2 h-4 w-4 inline-block align-[-2px]" viewBox="0 0 24 24" fill="none" aria-hidden="true"><circle class="opacity-25" cx="12" cy="12" r="10" stroke="currentColor" stroke-width="4"></circle><path class="opacity-75" fill="currentColor" d="M4 12a8 8 0 018-8v4a4 4 0 00-4 4H4z"></path></svg>';

const BB_MESSAGE_STYLES = {
  success: "rounded-xl border px-4 py-3 text-sm font-medium bg-emerald-50 dark:bg-emerald-950/40 border-emerald-200 dark:border-emerald-900 text-emerald-800 dark:text-emerald-200",
  error: "rounded-xl border px-4 py-3 text-sm font-medium bg-red-50 dark:bg-red-950/40 border-red-200 dark:border-red-900 text-red-800 dark:text-red-200",
  info: "rounded-xl border px-4 py-3 text-sm font-medium bg-blue-50 dark:bg-blue-950/40 border-blue-200 dark:border-blue-900 text-blue-800 dark:text-blue-200",
};

function bbAttr(el, name, fallback = null) {
  if (!el || !el.hasAttribute(name)) return fallback;
  const v = el.getAttribute(name);
  return v === "" ? true : v;
}

function bbIsOn(el, name) {
  const v = bbAttr(el, name);
  return v !== null && v !== "false";
}

function bbSetBusy(buttons, busyButton) {
  const restore = [];
  buttons.forEach((btn) => {
    if (!btn || btn.disabled) return;
    const state = { btn, html: btn.innerHTML, value: btn.value };
    btn.disabled = true;
    btn.setAttribute("aria-busy", "true");
    if (btn === busyButton && btn.getAttribute("data-loading") !== "false") {
      const text = btn.getAttribute("data-loading-text");
      if (btn.tagName === "INPUT") {
        if (text) btn.value = text;
      } else btn.innerHTML = BB_SPINNER + (text ? bbEscapeHtml(text) : btn.innerHTML);
    }
    restore.push(state);
  });
  return () =>
    restore.forEach(({ btn, html, value }) => {
      btn.disabled = false;
      btn.removeAttribute("aria-busy");
      if (btn.tagName === "INPUT") btn.value = value;
      else btn.innerHTML = html;
    });
}

function bbFormBody(form, submitter) {
  const fd = new FormData(form);
  if (submitter && submitter.name) fd.append(submitter.name, submitter.value);
  const hasFile = Array.from(form.querySelectorAll('input[type="file"]')).some((i) => i.files && i.files.length);
  if (hasFile || (form.getAttribute("enctype") || "").includes("multipart")) return { form: fd };
  const data = Object.create(null); // a field may be called "constructor"
  for (const [k, v] of fd.entries()) {
    if (k === "_csrf") continue;
    if (k in data) data[k] = [].concat(data[k], v);
    else data[k] = v;
  }
  form.querySelectorAll('input[type="checkbox"][data-unchecked]').forEach((box) => {
    if (box.name && !box.checked && !(box.name in data)) data[box.name] = box.getAttribute("data-unchecked");
  });
  form.querySelectorAll('select[multiple][name], input[type="checkbox"][data-array][name]').forEach((f) => {
    if (f.name in data && !Array.isArray(data[f.name])) data[f.name] = [data[f.name]];
    else if (!(f.name in data)) data[f.name] = [];
  });
  return { json: data };
}

function bbResult(res, error) {
  const data = error ? error.data || { message: error.message } : res;
  let ok = !error;
  if (data && typeof data === "object" && !Array.isArray(data)) {
    if (data.success === false || data.ok === false || data.error === true) ok = false;
  }
  let message = "";
  if (data && typeof data === "object") message = data.message || data.msg || data.detail || (typeof data.error === "string" ? data.error : "") || "";
  if (!message && error) message = error.status === 422 ? bbText("check") : error.message || bbText("failed");
  let errors = [];
  if (data && typeof data === "object") {
    if (Array.isArray(data.errors)) errors = data.errors;
    else if (data.errors && typeof data.errors === "object") errors = Object.entries(data.errors).map(([field, msg]) => ({ field, message: Array.isArray(msg) ? msg[0] : msg }));
  }
  const type = (data && typeof data === "object" && data.type) || (ok ? "success" : "error");
  return { ok, message: String(message || ""), data, errors, type, status: error ? error.status : 200 };
}

function bbClearFieldErrors(form) {
  if (!form) return;
  form.querySelectorAll("[data-bb-field-error]").forEach((el) => el.remove());
  form.querySelectorAll("[data-error-for]").forEach((el) => {
    el.textContent = "";
    el.hidden = true;
  });
  form.querySelectorAll('[aria-invalid="true"]').forEach((el) => el.removeAttribute("aria-invalid"));
}

function bbShowFieldErrors(form, errors) {
  if (!form || !errors.length) return;
  let first = null;
  const pairs = [];
  errors.forEach((item) => {
    if (!item || typeof item !== "object") return;
    if ("field" in item) pairs.push([item.field, item.message]);
    else Object.entries(item).forEach(([k, v]) => pairs.push([k, v]));
  });
  const shown = new Set();
  pairs.forEach(([name, msg]) => {
    if (shown.has(name)) return;
    shown.add(name);
    const field = form.querySelector(`[name="${CSS.escape(name)}"]`);
    const holder = form.querySelector(`[data-error-for="${CSS.escape(name)}"]`);
    if (field) field.setAttribute("aria-invalid", "true");
    if (holder) {
      holder.textContent = String(msg);
      holder.hidden = false;
      holder.classList.remove("hidden");
    } else if (field) {
      const p = document.createElement("p");
      p.setAttribute("data-bb-field-error", "");
      p.className = "mt-1 text-xs font-medium text-red-600 dark:text-red-400";
      p.textContent = String(msg);
      field.insertAdjacentElement("afterend", p);
    }
    if (!first && field) first = field;
  });
  if (first && typeof first.focus === "function") first.focus();
}

function bbShowMessage(el, result) {
  const sel = bbAttr(el, "data-message");
  const box = typeof sel === "string" ? document.querySelector(sel) : el.tagName === "FORM" ? el.querySelector("[data-message]") : null;
  if (!box || !result.message) return;
  if (box._bbBase === undefined) box._bbBase = box.className.replace(/\bhidden\b/g, "").trim();
  box.className = `${box._bbBase} ${BB_MESSAGE_STYLES[result.ok ? (result.type === "info" ? "info" : "success") : "error"]}`.trim();
  box.setAttribute("role", result.ok ? "status" : "alert");
  box.textContent = result.message;
  box.hidden = false;
}

function bbFeedback(el, result) {
  if (!result.message) return;
  const type = result.ok ? (result.type === "info" ? "info" : "success") : "error";
  if (bbIsOn(el, "data-snackbar")) bb("snackbar", { message: result.message, type });
  if (bbIsOn(el, "data-toast")) {
    const okTitle = bbAttr(el, "data-toast");
    const errTitle = bbAttr(el, "data-toast-error");
    const title = result.ok ? (typeof okTitle === "string" ? okTitle : bbText("done")) : typeof errTitle === "string" ? errTitle : bbText("error");
    bb("toast", { title, description: result.message, type });
  }
  bbShowMessage(el, result);
}

function bbSwap(el, result) {
  const sel = bbAttr(el, "data-target");
  if (typeof sel !== "string") return;
  const target = document.querySelector(sel);
  if (!target) return;
  const data = result.data;
  const html = typeof data === "string" ? data : data && typeof data.html === "string" ? data.html : null;
  const mode = bbAttr(el, "data-swap", "inner");
  if (html === null) {
    if (data && typeof data === "object") target.textContent = result.message || "";
    return;
  }
  if (mode === "text") target.textContent = html;
  else if (mode === "outer") target.outerHTML = html;
  else if (mode === "append") target.insertAdjacentHTML("beforeend", html);
  else if (mode === "prepend") target.insertAdjacentHTML("afterbegin", html);
  else target.innerHTML = html;
  if (mode !== "text") {
    const root = mode === "outer" ? document : target;
    bbInitComponents(root);
    bbInitUtilities(root);
    bbInitSSE(root);
    Bluebird.hydrate(root);
  }
}

function bbRefresh(selector) {
  String(selector)
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean)
    .forEach((sel) => {
      if (sel === "page") return Bluebird.reload();
      document.querySelectorAll(sel).forEach((el) => {
        if (el.hasAttribute("data-bb-datatable")) {
          const dt = el._bbDatatable;
          if (dt && typeof dt.destroy === "function") dt.destroy();
          el._bbDatatable = null;
          bbInitDataTable(el);
        } else if (el.hasAttribute("data-src")) {
          Bluebird.renderPartial(el.getAttribute("data-src"), el);
        } else if (typeof el.refresh === "function") el.refresh();
        el.dispatchEvent(new CustomEvent("bb:refresh", { bubbles: true }));
      });
    });
}

async function bbRequest(el, { url, method, json, form, submitter }) {
  const buttons =
    el.tagName === "FORM"
      ? Array.from(el.querySelectorAll('button[type="submit"], button:not([type]), input[type="submit"]')).concat(el.getAttribute("id") ? Array.from(document.querySelectorAll(`button[form="${CSS.escape(el.getAttribute("id"))}"], input[type="submit"][form="${CSS.escape(el.getAttribute("id"))}"]`)) : [])
      : [el];
  const busy = submitter || (el.tagName === "FORM" ? buttons[0] : el);
  const release = bbSetBusy(buttons, busy);
  const timeoutMs = Number(bbAttr(el, "data-timeout", 30000)) || 30000;
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeoutMs);
  el.setAttribute("aria-busy", "true");
  bbClearFieldErrors(el.tagName === "FORM" ? el : null);
  el.dispatchEvent(new CustomEvent("bb:request", { detail: { url, method }, bubbles: true }));
  let result;
  try {
    const res = await Http(url, method, json || false, form || false, { "X-BB-Action": "1" }, { signal: controller.signal });
    result = bbResult(res, null);
  } catch (error) {
    let failure = error;
    if (error && error.name === "AbortError") failure = new Error(bbText("timeout")); // its message is read-only
    else if (error instanceof TypeError) failure = new Error(bbText("offline")); // fetch: network error
    result = bbResult(null, failure);
  } finally {
    clearTimeout(timer);
    release();
    el.removeAttribute("aria-busy");
  }
  if (!result.ok && el.tagName === "FORM") bbShowFieldErrors(el, result.errors);
  bbFeedback(el, result);
  el.dispatchEvent(new CustomEvent(result.ok ? "bb:success" : "bb:error", { detail: result, bubbles: true }));
  const cbName = bbAttr(el, "data-callback");
  if (typeof cbName === "string") {
    const fn = bbResolveFn(cbName);
    if (typeof fn === "function") {
      try {
        fn(result.data, el, result);
      } catch (err) {
        console.error("[bluebird] data-callback failed:", err);
      }
    } else console.warn(`[bluebird] data-callback "${cbName}" is not a global function`);
  }
  if (!result.ok) return result;

  bbSwap(el, result);
  const refresh = bbAttr(el, "data-refresh");
  if (typeof refresh === "string") bbRefresh(refresh);
  if (el.tagName === "FORM" && bbIsOn(el, "data-reset")) {
    const names = bbAttr(el, "data-reset");
    if (typeof names === "string") {
      names.split(",").map((n) => n.trim()).filter(Boolean).forEach((name) => {
        el.querySelectorAll(`[name="${CSS.escape(name)}"]`).forEach((f) => {
          if (f.type === "checkbox" || f.type === "radio") f.checked = f.defaultChecked;
          else f.value = "";
        });
      });
    } else el.reset();
  }
  if (bbIsOn(el, "data-close-modal")) {
    const d = el.closest("dialog");
    if (d) d.close();
  }
  const attrRedirect = bbAttr(el, "data-redirect");
  const redirect = (typeof attrRedirect === "string" && attrRedirect) || (result.data && typeof result.data === "object" && (result.data.redirect || result.data.redirect_url));
  if (redirect) {
    const go = () => (bbIsOn(el, "data-no-router") && bbUrlKind(redirect) ? (location.href = redirect) : (Bluebird.clearPrefetch(), Bluebird.navigate(redirect, { full: true })));
    const delay = Number(bbAttr(el, "data-redirect-delay", result.message && (bbIsOn(el, "data-toast") || bbIsOn(el, "data-snackbar")) ? 500 : 0)) || 0;
    delay ? setTimeout(go, delay) : go();
  } else if (bbIsOn(el, "data-reload")) {
    Bluebird.reload();
  }
  return result;
}

function bbSubmitForm(form, submitter) {
  if (form.getAttribute("aria-busy") === "true") return null;
  form.querySelectorAll("[data-match]").forEach((input) => {
    const other = form.querySelector(`[name="${CSS.escape(input.getAttribute("data-match"))}"]`);
    input.setCustomValidity(other && other.value !== input.value ? input.getAttribute("data-match-message") || bbText("mismatch") : "");
  });
  if (!bbIsOn(form, "data-novalidate") && !form.noValidate && !form.checkValidity()) {
    form.reportValidity();
    return null;
  }
  const url = (submitter && submitter.getAttribute("formaction")) || form.getAttribute("action") || location.pathname;
  const method = (bbAttr(form, "data-method") || (submitter && submitter.getAttribute("formmethod")) || form.getAttribute("method") || "POST").toUpperCase();
  const body = bbFormBody(form, submitter);
  if (method === "GET" && body.json) {
    const qs = new URLSearchParams(body.json).toString();
    return bbRequest(form, { url: qs ? `${url}${url.includes("?") ? "&" : "?"}${qs}` : url, method, submitter });
  }
  return bbRequest(form, { url, method, json: body.json, form: body.form, submitter });
}

function bbRunAction(el) {
  if (el.getAttribute("aria-busy") === "true" || el.disabled) return null;
  const url = bbAttr(el, "data-action");
  if (typeof url !== "string") return null;
  const method = String(bbAttr(el, "data-method", "POST")).toUpperCase();
  let json = false;
  const raw = bbAttr(el, "data-body");
  if (typeof raw === "string") {
    try {
      json = JSON.parse(raw);
    } catch {
      console.error("[bluebird] data-body must be valid JSON:", raw);
      return null;
    }
  }
  const include = bbAttr(el, "data-include");
  if (typeof include === "string") {
    const src = document.querySelector(include);
    if (src) {
      const extra = src.tagName === "FORM" ? bbFormBody(src).json || {} : Object.fromEntries(Array.from(src.querySelectorAll("[name]")).map((i) => [i.name, i.value]));
      json = Object.assign({}, extra, json || {});
    }
  }
  if (method === "GET" && json) {
    const qs = new URLSearchParams(json).toString();
    return bbRequest(el, { url: `${url}${url.includes("?") ? "&" : "?"}${qs}`, method });
  }
  return bbRequest(el, { url, method, json: json || (method === "GET" ? false : {}) });
}

const BB_FORM_SELECTOR = "form[data-bb-form], form[data-snackbar], form[data-toast], form[data-target], form[data-redirect]";

if (typeof window !== "undefined" && !window.__BB_ACTIONS_BOUND__) {
  window.__BB_ACTIONS_BOUND__ = true;
  // Capture phase: data-confirm stops any form (native, data-navigate or
  // data-bb-form) and submits it again once accepted.
  document.addEventListener(
    "submit",
    async (e) => {
      const form = e.target;
      if (!form.hasAttribute || !form.hasAttribute("data-confirm")) return;
      if (form._bbConfirmed) {
        form._bbConfirmed = false;
        return;
      }
      e.preventDefault();
      e.stopImmediatePropagation();
      const submitter = e.submitter || null;
      if (!(await bbConfirm({ title: form.getAttribute("data-confirm") || bbText("confirm"), danger: form.hasAttribute("data-danger"), confirmText: form.getAttribute("data-confirm-text") || undefined }))) return;
      form._bbConfirmed = true;
      submitter && submitter.isConnected && !submitter.disabled ? HTMLFormElement.prototype.requestSubmit.call(form, submitter) : HTMLFormElement.prototype.requestSubmit.call(form);
      form._bbConfirmed = false; // the browser found an invalid field
    },
    true
  );
  document.addEventListener("submit", async (e) => {
    if (e.defaultPrevented) return;
    const form = e.target.closest ? e.target.closest(BB_FORM_SELECTOR) : null;
    if (!form || form.hasAttribute("data-native")) return;
    e.preventDefault();
    bbSubmitForm(form, e.submitter || null);
  });
  document.addEventListener("click", (e) => {
    if (e.defaultPrevented || e.button !== 0) return;
    const el = e.target.closest && e.target.closest("[data-action]:not(form)");
    if (!el) return;
    e.preventDefault();
    bbRunAction(el);
  });
  document.addEventListener("input", (e) => {
    const field = e.target;
    if (field && field.hasAttribute && field.hasAttribute("data-match")) field.setCustomValidity("");
    if (!field || field.getAttribute("aria-invalid") !== "true") return;
    field.removeAttribute("aria-invalid");
    const next = field.nextElementSibling;
    if (next && next.hasAttribute("data-bb-field-error")) next.remove();
    const holder = field.form && field.name ? field.form.querySelector(`[data-error-for="${CSS.escape(field.name)}"]`) : null;
    if (holder) {
      holder.textContent = "";
      holder.hidden = true;
    }
  });
}

/* Server-Sent Events ────────────────────────────────────────────────────────
 *   const feed = bluebird.sse("/events"); feed.on("notice", (d) => bb("toast", {title: d.message}));
 *   <div data-sse="/events" data-sse-event="notice" data-sse-swap="append|prepend|inner|text" data-sse-toast data-sse-callback="fn">
 * Streams opened by a page close when the SPA leaves it (unless persist / data-sse-persist).
 */
class BBSSE {
  constructor(url, options = {}) {
    this.url = url;
    this.options = Object.assign({ persist: false, withCredentials: true }, options);
    this.listeners = new Map();
    this.closed = false;
    this.source = new EventSource(url, { withCredentials: this.options.withCredentials });
    this.source.addEventListener("open", () => this._emit("open", null));
    this.source.addEventListener("error", () => this._emit("error", null));
    this.source.addEventListener("message", (e) => this._emit("message", this._parse(e.data)));
    if (!this.options.persist) {
      this._onLeave = () => this.close();
      window.addEventListener("bb:before-swap", this._onLeave, { once: true });
    }
  }
  _parse(raw) {
    try {
      return JSON.parse(raw);
    } catch {
      return raw;
    }
  }
  _emit(event, data) {
    (this.listeners.get(event) || []).forEach((cb) => {
      try {
        cb(data);
      } catch (err) {
        console.error(`[bluebird sse] "${event}" listener failed:`, err);
      }
    });
  }
  on(event, cb) {
    if (!this.listeners.has(event)) {
      this.listeners.set(event, []);
      if (!["open", "error", "message"].includes(event)) this.source.addEventListener(event, (e) => this._emit(event, this._parse(e.data)));
    }
    this.listeners.get(event).push(cb);
    return this;
  }
  close() {
    if (this.closed) return;
    this.closed = true;
    try {
      this.source.close();
    } catch {}
    if (this._onLeave) window.removeEventListener("bb:before-swap", this._onLeave);
  }
}

function bbInitSSE(root = document) {
  root.querySelectorAll("[data-sse]").forEach((el) => {
    if (el._bbSSE && !el._bbSSE.closed) return;
    const stream = new BBSSE(el.getAttribute("data-sse"), { persist: el.hasAttribute("data-sse-persist") });
    el._bbSSE = stream;
    stream.on(el.getAttribute("data-sse-event") || "message", (data) => {
      if (!el.isConnected && !el.hasAttribute("data-sse-persist")) return stream.close(); // replaced by a partial
      const mode = el.getAttribute("data-sse-swap");
      const html = data && typeof data === "object" && typeof data.html === "string" ? data.html : null;
      const text = typeof data === "string" ? data : data && typeof data === "object" ? data.message || data.text || "" : String(data);
      if (mode) {
        if (html !== null && mode !== "text") {
          if (mode === "append") el.insertAdjacentHTML("beforeend", html);
          else if (mode === "prepend") el.insertAdjacentHTML("afterbegin", html);
          else el.innerHTML = html;
          bbInitComponents(el);
        } else if (mode === "append" || mode === "prepend") {
          const line = document.createElement("div");
          line.textContent = text;
          mode === "append" ? el.appendChild(line) : el.prepend(line);
        } else el.textContent = text;
      }
      if (el.hasAttribute("data-sse-toast") && text) bb("toast", { title: el.getAttribute("data-sse-toast") || "", description: text, type: (data && data.type) || "info" });
      const cb = bbResolveFn(el.getAttribute("data-sse-callback"));
      if (cb) cb(data, el);
    });
  });
}

/* WebSocket client ──────────────────────────────────────────────────────────
 *   const socket = bluebird.ws("/ws", { rooms: ["lobby"] });
 *   socket.on("chat", (data) => …);           // server type "chat"
 *   socket.send("chat", { text: "hola" });    // queued while offline
 *   socket.join("room:1"); socket.leave("room:1");
 *   socket.on("open" | "close" | "reconnecting" | "message", fn);
 * Reconnects with exponential backoff + jitter, sends heartbeats, re-joins
 * rooms after reconnecting and closes when the SPA leaves the page (unless
 * { persist: true }). The session cookie authenticates the connection.
 */
class BBSocket {
  constructor(url, options = {}) {
    this.options = Object.assign({ persist: false, rooms: [], heartbeat: 25000, maxDelay: 15000, minDelay: 500, maxQueue: 200, protocols: undefined }, options);
    this.url = BBSocket.resolve(url);
    this.listeners = new Map();
    this.queue = [];
    this.rooms = new Set(this.options.rooms);
    this.attempt = 0;
    this.closedByUser = false;
    this.ws = null;
    this._timers = {};
    this._onOnline = () => this.state !== "open" && this._reconnectNow();
    window.addEventListener("online", this._onOnline);
    this._onVisible = () => document.visibilityState === "visible" && this.state === "closed" && !this.closedByUser && this._reconnectNow();
    document.addEventListener("visibilitychange", this._onVisible);
    if (!this.options.persist) {
      this._onLeave = () => this.close();
      window.addEventListener("bb:before-swap", this._onLeave, { once: true });
    }
    this.connect();
  }
  static resolve(url) {
    if (/^wss?:\/\//.test(url)) return url;
    const proto = location.protocol === "https:" ? "wss:" : "ws:";
    return `${proto}//${location.host}${url.startsWith("/") ? url : "/" + url}`;
  }
  get state() {
    if (!this.ws) return "closed";
    return ["connecting", "open", "closing", "closed"][this.ws.readyState];
  }
  connect() {
    clearTimeout(this._timers.retry);
    try {
      this.ws = new WebSocket(this.url, this.options.protocols);
    } catch (err) {
      return this._scheduleReconnect();
    }
    this.ws.onopen = () => {
      const reconnected = this.attempt > 0;
      this.attempt = 0;
      this.rooms.forEach((room) => this._raw({ type: "join", room }));
      while (this.queue.length && this.ws.readyState === 1) this.ws.send(this.queue.shift());
      this._heartbeat();
      this._emit("open", { reconnected });
    };
    this.ws.onmessage = (e) => {
      this._alive = true;
      let msg;
      try {
        msg = JSON.parse(e.data);
      } catch {
        msg = { type: "message", data: e.data };
      }
      if (msg.type === "pong") return;
      this._emit("message", msg);
      if (msg.type) this._emit(msg.type, msg.data, msg);
    };
    this.ws.onclose = (e) => {
      clearInterval(this._timers.heartbeat);
      this._emit("close", { code: e.code, reason: e.reason });
      if (!this.closedByUser && e.code !== 1008 && e.code !== 4401) this._scheduleReconnect();
    };
    this.ws.onerror = () => this._emit("error", null);
  }
  _scheduleReconnect() {
    if (this.closedByUser) return;
    this.attempt++;
    const base = Math.min(this.options.maxDelay, this.options.minDelay * 2 ** (this.attempt - 1));
    const delay = Math.round(base / 2 + Math.random() * (base / 2));
    this._emit("reconnecting", { attempt: this.attempt, delay });
    this._timers.retry = setTimeout(() => this.connect(), delay);
  }
  _reconnectNow() {
    if (this.closedByUser) return;
    clearTimeout(this._timers.retry);
    if (this.ws && this.ws.readyState <= 1) return;
    this.connect();
  }
  _heartbeat() {
    clearInterval(this._timers.heartbeat);
    if (!this.options.heartbeat) return;
    this._alive = true;
    this._timers.heartbeat = setInterval(() => {
      if (!this._alive) {
        // No answer since the last ping: the network went away without closing.
        const dead = this.ws;
        dead.onclose = dead.onmessage = null;
        dead.close();
        clearInterval(this._timers.heartbeat);
        this.ws = null;
        this._emit("close", { code: 1006, reason: "heartbeat timeout" });
        this._scheduleReconnect();
        return;
      }
      this._alive = false;
      this._raw({ type: "ping" });
    }, this.options.heartbeat);
  }
  _raw(obj) {
    const payload = JSON.stringify(obj);
    if (this.ws && this.ws.readyState === 1) this.ws.send(payload);
    else if (obj.type !== "ping" && obj.type !== "join") {
      this.queue.push(payload);
      if (this.queue.length > this.options.maxQueue) this.queue.shift();
    }
  }
  _emit(event, data, msg) {
    (this.listeners.get(event) || []).forEach((cb) => {
      try {
        cb(data, msg);
      } catch (err) {
        console.error(`[bluebird ws] "${event}" listener failed:`, err);
      }
    });
  }
  on(event, cb) {
    if (!this.listeners.has(event)) this.listeners.set(event, []);
    this.listeners.get(event).push(cb);
    return () => this.off(event, cb);
  }
  off(event, cb) {
    const list = this.listeners.get(event);
    if (list) this.listeners.set(event, list.filter((x) => x !== cb));
  }
  send(type, data, room) {
    this._raw(room ? { type, data, room } : { type, data });
    return this;
  }
  join(room) {
    this.rooms.add(room);
    this._raw({ type: "join", room });
    return this;
  }
  leave(room) {
    this.rooms.delete(room);
    this._raw({ type: "leave", room });
    return this;
  }
  close() {
    this.closedByUser = true;
    clearTimeout(this._timers.retry);
    clearInterval(this._timers.heartbeat);
    window.removeEventListener("online", this._onOnline);
    document.removeEventListener("visibilitychange", this._onVisible);
    if (this._onLeave) window.removeEventListener("bb:before-swap", this._onLeave);
    if (this.ws) {
      try {
        this.ws.close(1000);
      } catch {}
    }
  }
}

/* DataTable ─────────────────────────────────────────────────────────────────
 * new BBDataTable("#el" | el, { data, columns:[{key,title}], rowsPerPage, search,
 *   pagination, summaryFields, idKey, breakpoint, sortable, edit(fn), delete(fn),
 *   editUrl:"/users/{id}/edit", deleteUrl:"/api/users/{id}" })
 * Desktop: <table>; mobile: cards. All values are escaped.
 */
class BBDataTable {
  constructor(container, options = {}) {
    this.container = typeof container === "string" ? document.querySelector(container.startsWith("#") ? container : "#" + container) : container;
    if (!this.container) return;
    this.options = Object.assign({ data: [], columns: [], rowsPerPage: 10, search: true, pagination: true, summaryFields: null, idKey: "id", edit: null, delete: null, editUrl: null, deleteUrl: null, breakpoint: 768, sortable: true, emptyText: bbText("empty") }, options);
    if (!this.options.columns.length && this.options.data.length) this.options.columns = Object.keys(this.options.data[0]).map((k) => ({ key: k, title: k }));
    if (!this.options.summaryFields) this.options.summaryFields = [this.options.columns[0] ? this.options.columns[0].key : this.options.idKey];
    this.currentPage = 1;
    this.sort = null;
    this.term = "";
    this.filteredData = [...this.options.data];
    this.isMobile = innerWidth < this.options.breakpoint;
    this._onResize = () => {
      const was = this.isMobile;
      this.isMobile = innerWidth < this.options.breakpoint;
      if (was !== this.isMobile) this.updateTable();
    };
    addEventListener("resize", this._onResize);
    this._onPageLoad = () => this.container && !this.container.isConnected && this.destroy();
    addEventListener("bb:page-load", this._onPageLoad);
    this.renderContainer();
    this.updateTable();
  }
  get hasActions() {
    const o = this.options;
    return !!(o.edit || o.delete || o.editUrl || o.deleteUrl);
  }
  destroy() {
    removeEventListener("resize", this._onResize);
    removeEventListener("bb:page-load", this._onPageLoad);
    if (this.container) this.container.innerHTML = "";
  }
  renderContainer() {
    this.container.innerHTML = `<section class="w-full flex flex-col gap-4">
      ${this.options.search ? `<div class="flex items-center justify-between gap-3"><input type="search" class="bb-dt-search w-full sm:w-72 px-4 py-2.5 text-sm bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-xl focus:outline-none focus:ring-2 focus:ring-blue-500/20 focus:border-blue-500" placeholder="${bbEscapeAttr(bbText("searchHint"))}" aria-label="${bbEscapeAttr(bbText("search"))}" /><span class="bb-dt-count text-xs text-slate-500"></span></div>` : ""}
      <div class="overflow-x-auto rounded-2xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 shadow-sm">
        <table class="bb-dt-table hidden w-full text-sm text-left border-collapse"></table>
        <div class="bb-dt-mobile p-3"></div>
      </div>
      ${this.options.pagination ? '<nav class="bb-dt-pagination flex flex-wrap items-center justify-center gap-1.5 py-2"></nav>' : ""}
    </section>`;
    const input = this.container.querySelector(".bb-dt-search");
    if (input) {
      let t;
      input.addEventListener("input", () => {
        clearTimeout(t);
        t = setTimeout(() => {
          this.term = input.value.toLowerCase().trim();
          this.applyFilter();
        }, 150);
      });
    }
  }
  applyFilter(keepPage = false) {
    const term = this.term;
    let rows = this.options.data.filter((item) => !term || this.options.columns.some((c) => String(item[c.key] ?? "").toLowerCase().includes(term)));
    if (this.sort) {
      const { key, dir } = this.sort;
      rows = rows.slice().sort((a, b) => {
        const x = a[key] ?? "";
        const y = b[key] ?? "";
        const r = typeof x === "number" && typeof y === "number" ? x - y : String(x).localeCompare(String(y), undefined, { numeric: true });
        return dir === "asc" ? r : -r;
      });
    }
    this.filteredData = rows;
    const pages = Math.max(1, Math.ceil(rows.length / this.options.rowsPerPage));
    this.currentPage = keepPage ? Math.min(this.currentPage, pages) : 1;
    this.updateTable();
  }
  pageItems() {
    if (!this.options.pagination) return this.filteredData;
    const start = (this.currentPage - 1) * this.options.rowsPerPage;
    return this.filteredData.slice(start, start + this.options.rowsPerPage);
  }
  /** Formats a value: column.format = "date" | "datetime" | "bool" | "money" | fn(value, row), or automatic. */
  cell(v, col, row) {
    const fmt = col && col.format;
    if (typeof fmt === "function") return bbEscapeHtml(fmt(v, row));
    if (fmt && typeof window[fmt] === "function") return bbEscapeHtml(window[fmt](v, row));
    if (v === undefined || v === null || v === "") return "-";
    const lang = document.documentElement.lang || undefined;
    if (fmt === "bool" || typeof v === "boolean") return v === true || v === 1 || v === "1" || v === "true" ? '<span class="text-emerald-600 dark:text-emerald-400 font-bold">✓</span>' : '<span class="text-slate-400">—</span>';
    if (fmt === "money") {
      try {
        return bbEscapeHtml(new Intl.NumberFormat(lang, { style: "currency", currency: (col && col.currency) || "USD" }).format(Number(v)));
      } catch {}
    }
    if (fmt === "date" || fmt === "datetime" || (typeof v === "string" && /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}/.test(v))) {
      const d = new Date(v);
      if (!isNaN(d.getTime())) {
        try {
          return bbEscapeHtml(new Intl.DateTimeFormat(lang, fmt === "date" ? { dateStyle: "medium" } : { dateStyle: "medium", timeStyle: "short" }).format(d));
        } catch {}
      }
    }
    return bbEscapeHtml(typeof v === "object" ? JSON.stringify(v) : v);
  }
  actionButtons(item, compact) {
    const id = bbEscapeAttr(item[this.options.idKey]);
    let html = "";
    const pad = compact ? "px-3 py-1.5" : "px-3 py-1.5";
    if (this.options.edit || this.options.editUrl) html += `<button type="button" class="bb-dt-edit ${pad} text-xs font-semibold rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-800 hover:bg-slate-50 dark:hover:bg-slate-700 cursor-pointer" data-id="${id}">${bbEscapeHtml(bbText("edit"))}</button>`;
    if (this.options.delete || this.options.deleteUrl) html += `<button type="button" class="bb-dt-delete ${pad} text-xs font-semibold rounded-lg bg-red-500/10 text-red-600 dark:text-red-400 hover:bg-red-500 hover:text-white cursor-pointer" data-id="${id}">${bbEscapeHtml(bbText("remove"))}</button>`;
    return html;
  }
  updateTable() {
    const table = this.container.querySelector(".bb-dt-table");
    const mobile = this.container.querySelector(".bb-dt-mobile");
    if (!table || !mobile) return;
    const count = this.container.querySelector(".bb-dt-count");
    if (count) count.textContent = `${this.filteredData.length} / ${this.options.data.length}`;
    if (this.isMobile) {
      table.classList.add("hidden");
      mobile.classList.remove("hidden");
      this.renderMobile(mobile);
    } else {
      table.classList.remove("hidden");
      mobile.classList.add("hidden");
      this.renderDesktop(table);
    }
    if (this.options.pagination) this.renderPagination();
  }
  renderDesktop(table) {
    const head = this.options.columns
      .map((c) => {
        const arrow = this.sort && this.sort.key === c.key ? (this.sort.dir === "asc" ? " ▲" : " ▼") : "";
        const sortable = this.options.sortable && c.sortable !== false;
        return `<th class="px-4 py-3.5 font-bold ${sortable ? "cursor-pointer select-none hover:text-slate-800 dark:hover:text-slate-200" : ""}" ${sortable ? `data-sort="${bbEscapeAttr(c.key)}"` : ""}>${bbEscapeHtml(c.title || c.key)}${arrow}</th>`;
      })
      .join("");
    const actionsHead = this.hasActions ? `<th class="px-4 py-3.5 font-bold text-right">${bbEscapeHtml(bbText("actions"))}</th>` : "";
    const body = this.pageItems()
      .map((item) => {
        const cells = this.options.columns.map((c) => `<td class="px-4 py-3.5 text-slate-700 dark:text-slate-300 align-middle">${this.cell(item[c.key], c, item)}</td>`).join("");
        const actions = this.hasActions ? `<td class="px-4 py-3.5 text-right"><div class="flex justify-end gap-2">${this.actionButtons(item)}</div></td>` : "";
        return `<tr class="border-b border-slate-100 dark:border-slate-800/60 hover:bg-slate-50/80 dark:hover:bg-slate-800/40">${cells}${actions}</tr>`;
      })
      .join("");
    table.innerHTML = `<thead><tr class="border-b border-slate-200 dark:border-slate-800 text-xs font-bold uppercase tracking-wider text-slate-500 dark:text-slate-400 bg-slate-50/60 dark:bg-slate-900/50">${head}${actionsHead}</tr></thead>
      <tbody>${body || `<tr><td colspan="100%" class="p-8 text-center text-slate-400">${bbEscapeHtml(this.options.emptyText)}</td></tr>`}</tbody>`;
    table.querySelectorAll("th[data-sort]").forEach((th) =>
      th.addEventListener("click", () => {
        const key = th.getAttribute("data-sort");
        this.sort = this.sort && this.sort.key === key ? { key, dir: this.sort.dir === "asc" ? "desc" : "asc" } : { key, dir: "asc" };
        this.applyFilter();
      })
    );
    this.bindActions(table);
  }
  renderMobile(container) {
    const items = this.pageItems();
    if (!items.length) {
      container.innerHTML = `<div class="p-6 text-center text-slate-400">${bbEscapeHtml(this.options.emptyText)}</div>`;
      return;
    }
    container.innerHTML = items
      .map((item) => {
        const summary = this.options.summaryFields.map((k) => item[k]).filter((v) => v !== undefined && v !== null && v !== "").map(bbEscapeHtml).join(" • ");
        const details = this.options.columns
          .filter((c) => !this.options.summaryFields.includes(c.key))
          .map((c) => `<div class="flex items-center justify-between gap-3 py-1 text-xs"><dt class="font-bold text-slate-400 uppercase">${bbEscapeHtml(c.title || c.key)}</dt><dd class="text-right text-slate-700 dark:text-slate-200 font-medium">${this.cell(item[c.key], c, item)}</dd></div>`)
          .join("");
        const actions = this.hasActions ? `<div class="flex justify-end gap-2 pt-2 border-t border-slate-100 dark:border-slate-800">${this.actionButtons(item, true)}</div>` : "";
        return `<article class="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-2xl p-4 mb-3 shadow-sm"><h3 class="font-bold text-sm pb-2 border-b border-slate-100 dark:border-slate-800 mb-2">${summary || "Item"}</h3><dl class="space-y-1 mb-3">${details}</dl>${actions}</article>`;
      })
      .join("");
    this.bindActions(container);
  }
  findItem(id) {
    return this.options.data.find((d) => String(d[this.options.idKey]) === String(id));
  }
  bindActions(root) {
    root.querySelectorAll(".bb-dt-edit").forEach((btn) =>
      btn.addEventListener("click", (e) => {
        const item = this.findItem(btn.getAttribute("data-id"));
        if (typeof this.options.edit === "function") return this.options.edit(e, item);
        if (this.options.editUrl) Bluebird.navigate(this.options.editUrl.replace("{id}", encodeURIComponent(btn.getAttribute("data-id"))));
      })
    );
    root.querySelectorAll(".bb-dt-delete").forEach((btn) =>
      btn.addEventListener("click", async (e) => {
        const id = btn.getAttribute("data-id");
        const item = this.findItem(id);
        if (typeof this.options.delete === "function") return this.options.delete(e, item);
        if (!this.options.deleteUrl) return;
        if (!(await bbConfirm({ title: bbText("removeTitle"), description: bbText("removeText"), confirmText: bbText("remove"), danger: true }))) return;
        try {
          const res = await Http(this.options.deleteUrl.replace("{id}", encodeURIComponent(id)), "DELETE");
          this.options.data = this.options.data.filter((d) => String(d[this.options.idKey]) !== String(id));
          this.applyFilter(true);
          const title = bbText("removed");
          const msg = (res && res.message) ? String(res.message).trim() : "";
          const description = msg && msg.toLowerCase() !== title.toLowerCase() ? msg : "";
          bb("toast", { title, description, type: "success" });
        } catch (err) {
          bb("toast", { title: bbText("error"), description: err.message, type: "error" });
        }
      })
    );
  }
  renderPagination() {
    const nav = this.container.querySelector(".bb-dt-pagination");
    if (!nav) return;
    const pages = Math.ceil(this.filteredData.length / this.options.rowsPerPage);
    if (pages <= 1) {
      nav.innerHTML = "";
      return;
    }
    const base = "px-3.5 py-2 text-xs font-bold rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 hover:bg-slate-100 dark:hover:bg-slate-800 disabled:opacity-40 disabled:pointer-events-none cursor-pointer";
    const active = "px-3.5 py-2 text-xs font-bold rounded-xl bg-blue-600 text-white shadow-sm";
    const p = this.currentPage;
    const nums = [];
    for (let i = 1; i <= pages; i++) if (i === 1 || i === pages || Math.abs(i - p) <= 1) nums.push(i);
    let html = `<button class="${base}" ${p === 1 ? "disabled" : ""} data-page="${p - 1}" aria-label="${bbEscapeAttr(bbText("previous"))}">«</button>`;
    let last = 0;
    for (const n of nums) {
      if (n - last > 1) html += '<span class="px-1 text-slate-400">…</span>';
      html += `<button class="${n === p ? active : base}" data-page="${n}">${n}</button>`;
      last = n;
    }
    html += `<button class="${base}" ${p === pages ? "disabled" : ""} data-page="${p + 1}" aria-label="${bbEscapeAttr(bbText("next"))}">»</button>`;
    nav.innerHTML = html;
    nav.querySelectorAll("button[data-page]").forEach((b) =>
      b.addEventListener("click", () => {
        const n = parseInt(b.getAttribute("data-page"), 10);
        if (n >= 1 && n <= pages) {
          this.currentPage = n;
          this.updateTable();
        }
      })
    );
  }
  updateData(rows) {
    this.options.data = rows;
    this.applyFilter(true);
  }
}

/* Http helper: JSON in/out, CSRF header, errors as exceptions ───────────────
 *   const users = await Http("/api/users");
 *   await Http("/api/users", "POST", { name: "Ana" });
 *   await Http("/upload", "POST", false, formData);
 */
async function Http(url = "/", method = "GET", body = false, bodyForm = false, headers = {}, opts = {}) {
  const meta = document.querySelector('meta[name="csrf-token"]') || document.querySelector('input[name="_csrf"]');
  const csrf = meta ? meta.getAttribute("content") || meta.value : null;
  const h = Object.assign({ Accept: "application/json", "X-Requested-With": "XMLHttpRequest" }, headers);
  // The token is only for this site: other origins must not receive it.
  if (csrf && bbUrlKind(url) === "local") h["X-CSRF-Token"] = csrf;
  const m = String(method || "GET").toUpperCase();
  const options = { method: m, headers: h, credentials: "same-origin" };
  if (opts.signal) options.signal = opts.signal;
  if (bodyForm) {
    options.body = bodyForm;
  } else if (body) {
    options.body = JSON.stringify(body);
    if (!h["Content-Type"]) h["Content-Type"] = "application/json";
  }
  if (m !== "GET" && window.Bluebird) Bluebird.clearPrefetch();
  const res = await fetch(url, options);
  const type = res.headers.get("content-type") || "";
  if (!res.ok) {
    let data;
    try {
      data = type.includes("application/json") ? await res.json() : { message: (await res.text()).slice(0, 300) || `HTTP ${res.status}` };
    } catch {
      data = { message: `HTTP ${res.status} ${res.statusText}` };
    }
    const error = new Error(data.message || data.msg || `HTTP ${res.status}`);
    error.status = res.status;
    error.data = data;
    throw error;
  }
  if (res.status === 204) return null;
  if (type.includes("application/json")) return res.json();
  return res.text();
}

if (typeof window !== "undefined") {
  window.BBDataTable = BBDataTable;
  window.BBSocket = BBSocket;
  window.BBSSE = BBSSE;
  window.Http = Http;
  window.bb = bb;
  window.bbConfirm = bbConfirm;
  Object.assign(window.Bluebird, {
    ui: bb,
    escape: bbEscapeHtml,
    http: Http,
    confirm: bbConfirm,
    toast: (title, description, type) => bb("toast", typeof title === "object" ? title : { title, description, type }),
    snackbar: (message, type) => bb("snackbar", typeof message === "object" ? message : { message, type }),
    ws: (url, options) => new BBSocket(url, options),
    sse: (url, options) => new BBSSE(url, options),
    submit: (form, submitter) => bbSubmitForm(typeof form === "string" ? document.querySelector(form) : form, submitter),
    action: (el) => bbRunAction(typeof el === "string" ? document.querySelector(el) : el),
    refresh: bbRefresh,
    drawer: (el, action, opts) => bbDrawer(typeof el === "string" ? document.querySelector(el) : el, action, opts),
    copy: bbCopyText,
    theme: bbToggleTheme,
  });
  window.bluebird = window.Bluebird;
  // Utilities, components and SSE on the first load (later loads use bb:page-load).
  const firstInit = () => {
    bbInitUtilities();
    bbInitComponents();
    bbInitSSE();
  };
  window.addEventListener("bb:page-load", (e) => {
    if (!e.detail || !e.detail.initial) bbInitSSE();
  });
  window.addEventListener("bb:partial-load", (e) => bbInitSSE((e.detail && e.detail.target) || document));
  if (document.readyState !== "loading") firstInit();
  else document.addEventListener("DOMContentLoaded", firstInit);
}
