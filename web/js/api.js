/* ==========================================================================
   api.js — the only place that talks to the JSON API.

   Every request goes out with `credentials: "same-origin"`, so the session
   cookie rides along, and every response is JSON in the one error shape the
   server uses: {"error":{"code","message"}}. A non-2xx reply becomes an
   ApiError carrying that code and message, so a page can show the server's own
   wording instead of inventing its own.

   Session pages call auth.requireSession(), which sends the browser to the
   login page when there is no session. Public pages call auth.session(), which
   resolves to null instead — a visitor on the landing page must not be bounced
   just because they are not logged in.
   ========================================================================== */

/** ApiError is a failed request, carrying the server's code and message. */
export class ApiError extends Error {
  constructor(message, status, code) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
  }
}

/** loginUrl is the login page, remembering where the visitor was headed. */
export function loginUrl() {
  const next = location.pathname + location.search;
  return `/login.html?next=${encodeURIComponent(next)}`;
}

/** redirectToLogin sends the browser to the login page, replacing history. */
export function redirectToLogin() {
  location.replace(loginUrl());
}

/**
 * request performs one JSON request. `body` is serialized when given. A 204 or
 * an empty body resolves to null; any non-2xx status throws an ApiError.
 */
async function request(method, path, body) {
  const res = await fetch(path, {
    method,
    credentials: "same-origin",
    headers: body === undefined ? undefined : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });

  // A body is optional (204 has none), so a parse failure is not an error here:
  // the status decides.
  const payload = await res.json().catch(() => null);

  if (!res.ok) {
    const error = payload?.error ?? {};
    throw new ApiError(error.message || res.statusText, res.status, error.code);
  }
  return payload;
}

export const api = {
  get: (path) => request("GET", path),
  post: (path, body) => request("POST", path, body),
  del: (path) => request("DELETE", path),
};

/** auth groups the credential endpoints, in the order a user meets them. */
export const auth = {
  /**
   * session resolves the signed-in user, or null when there is none. It never
   * redirects, so a public page can ask without bouncing its visitor.
   */
  async session() {
    try {
      const payload = await api.get("/api/auth/me");
      return payload?.user ?? null;
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) return null;
      throw err;
    }
  },

  /**
   * requireSession resolves the signed-in user, or sends the browser to the
   * login page. Use it at the top of a page that is useless without a session;
   * it returns the user so the page can greet them.
   */
  async requireSession() {
    const user = await this.session();
    if (!user) {
      redirectToLogin();
      return null;
    }
    return user;
  },

  signup: (email, password, name) => api.post("/api/auth/signup", { email, password, name }),
  login: (email, password) => api.post("/api/auth/login", { email, password }),
  logout: () => api.post("/api/auth/logout"),

  // The reset request answers the same way for every address, so the caller
  // must not treat success as proof that an account exists.
  requestReset: (email) => api.post("/api/auth/reset/request", { email }),
  confirmReset: (token, password) => api.post("/api/auth/reset/confirm", { token, password }),

  verify: (token) => api.post("/api/auth/verify", { token }),

  changePassword: (currentPassword, newPassword) =>
    api.post("/api/auth/password", {
      current_password: currentPassword,
      new_password: newPassword,
    }),

  deleteAccount: () => api.del("/api/auth/me"),
};
