/* ==========================================================================
   components.js — shared header/footer without a build step.

   Usage in any page:
     <site-header></site-header>   ... page content ...   <site-footer></site-footer>
     <script type="module" src="/js/components.js"></script>

   Each custom element fetches its HTML fragment from /partials once and
   injects it (light DOM, so existing CSS keeps working). The active nav link
   is marked with aria-current="page".

   The header also renders the session: the nav's data-auth="out" links (log in,
   get started) are for visitors with no session and its data-auth="in" button
   (log out) for signed-in ones.
   ========================================================================== */

import { auth } from "/js/api.js";

/** Fragment cache: one network request per partial, shared across instances. */
const fragmentCache = new Map();

function loadFragment(url) {
  if (!fragmentCache.has(url)) {
    fragmentCache.set(
      url,
      fetch(url, { headers: { Accept: "text/html" } }).then((res) => {
        if (!res.ok) throw new Error(`Failed to load ${url}: ${res.status}`);
        return res.text();
      }),
    );
  }
  return fragmentCache.get(url);
}

/** Mark the nav link matching the current path as the active one. */
function markActiveLink(root) {
  const current = normalize(location.pathname);
  for (const link of root.querySelectorAll(".site-nav a")) {
    if (normalize(new URL(link.getAttribute("href"), location.origin).pathname) === current) {
      link.setAttribute("aria-current", "page");
    }
  }
}

/** Treat "/" and "/index.html" as the same page. */
function normalize(path) {
  return path.replace(/\/index\.html$/, "/");
}

/**
 * applySession swaps the header's signed-out links for the log-out button when
 * there is a session, and wires that button to end it. It never throws: the
 * header must still render when the API is unreachable, which is why the
 * signed-out links are the markup's default.
 */
async function applySession(root) {
  let user = null;
  try {
    user = await auth.session();
  } catch {
    /* Leave the default, signed-out links alone. */
  }

  const state = user ? "in" : "out";
  for (const el of root.querySelectorAll("[data-auth]")) {
    el.hidden = el.dataset.auth !== state;
  }

  const logout = root.querySelector("[data-action=logout]");
  if (!logout) return;
  logout.addEventListener("click", async () => {
    logout.disabled = true;
    try {
      await auth.logout();
    } catch {
      /* Logging out is best effort; the cookie is cleared either way. */
    }
    location.assign("/index.html");
  });
}

class SiteHeader extends HTMLElement {
  async connectedCallback() {
    try {
      this.innerHTML = await loadFragment("/partials/header.html");
      markActiveLink(this);
    } catch {
      // Minimal fallback so a missing partial never leaves the page stuck.
      this.innerHTML =
        '<header class="site-header"><div class="container">' +
        '<a class="brand" href="/index.html">ResumeTitan</a></div></header>';
      return;
    }
    // The nav's links depend on whether there is a session, so this runs after
    // the fragment is in place rather than blocking the header's paint.
    void applySession(this);
  }
}

class SiteFooter extends HTMLElement {
  async connectedCallback() {
    try {
      this.innerHTML = await loadFragment("/partials/footer.html");
    } catch {
      /* Non-critical: fail silently. */
    }
  }
}

customElements.define("site-header", SiteHeader);
customElements.define("site-footer", SiteFooter);
