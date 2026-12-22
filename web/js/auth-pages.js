/* ==========================================================================
   auth-pages.js — behavior for the auth pages.

   Two kinds of page, each naming itself on <body data-page="…">:

     form pages  — signup, login, reset-request: the visitor fills in
                   <form data-auth-form> and is sent on their way.
     token pages — reset-confirm, verify-email: the visitor arrived from an
                   emailed link, which carries ?token=.

   Field values are passed through untouched: the server normalizes the email
   itself, and a password must reach it exactly as typed.

   A page shows one block at a time: [data-state="form"], "done", "dead".
   ========================================================================== */

import { ApiError, auth } from "/js/api.js";

/** messageFor turns a thrown error into something worth showing a person. */
function messageFor(err) {
  if (err instanceof ApiError) return err.message || "Something went wrong.";
  return "Could not reach the server. Check your connection and try again.";
}

/** show reveals one of the page's state blocks and hides the rest. */
function show(name) {
  for (const el of document.querySelectorAll("[data-state]")) {
    el.hidden = el.dataset.state !== name;
  }
}

/** fail ends the page on a single explanation, with its own way forward. */
function fail(message) {
  const reason = document.querySelector("[data-reason]");
  if (reason) reason.textContent = message;
  show("dead");
}

/** showError writes the message into the form's role="alert" element. */
function showError(form, message) {
  const box = form.querySelector("[data-error]");
  if (!box) return;
  box.textContent = message;
  box.hidden = false;
}

function clearError(form) {
  const box = form.querySelector("[data-error]");
  if (!box) return;
  box.hidden = true;
  box.textContent = "";
}

/** setBusy disables the submit buttons so a form cannot be sent twice. */
function setBusy(form, busy) {
  form.setAttribute("aria-busy", String(busy));
  for (const button of form.querySelectorAll("button[type=submit]")) {
    button.disabled = busy;
  }
}

/** field reads the current value of the input called name. */
function field(form, name) {
  return form.querySelector(`[name="${name}"]`)?.value ?? "";
}

/**
 * submit wires the common parts of a form: busy state, one handler, and a
 * failure policy. onError defaults to an inline message; a page whose failure
 * is final passes its own.
 */
function submit(form, handle, onError) {
  const report = onError ?? ((message) => showError(form, message));
  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    clearError(form);
    setBusy(form, true);
    try {
      await handle();
    } catch (err) {
      report(messageFor(err), err);
    } finally {
      setBusy(form, false);
    }
  });
}

/**
 * nextAfterLogin is the local path to return to once signed in. It comes from
 * the query string, so anything that is not a plain path on this origin is
 * ignored: a crafted ?next= must not turn the login page into an open redirect.
 */
function nextAfterLogin() {
  const next = new URLSearchParams(location.search).get("next");
  if (!next || !next.startsWith("/") || next.startsWith("//")) {
    return "/dashboard.html";
  }
  return next;
}

/** tokenFromQuery is the ?token= the emailed link arrived with. */
function tokenFromQuery() {
  return new URLSearchParams(location.search).get("token") ?? "";
}

/** formPages are the pages the visitor fills in. */
const formPages = {
  /** signup: create the account, then go straight to the dashboard. */
  signup(form) {
    submit(form, async () => {
      await auth.signup(field(form, "email"), field(form, "password"), field(form, "name"));
      location.assign("/dashboard.html");
    });
  },

  /** login: on success, return to wherever the visitor was headed. */
  login(form) {
    submit(form, async () => {
      await auth.login(field(form, "email"), field(form, "password"));
      location.assign(nextAfterLogin());
    });
  },

  /**
   * reset-request: swap the form for a confirmation. The server answers the
   * same way for every address, so the wording must never suggest that the
   * address is registered.
   */
  "reset-request"(form) {
    submit(form, async () => {
      await auth.requestReset(field(form, "email"));
      show("done");
    });
  },
};

/** tokenPages are the pages the emailed links land on. */
const tokenPages = {
  /** reset-confirm: the link chooses the token; the visitor chooses the password. */
  "reset-confirm"(token, form) {
    if (!token) {
      fail("This link is missing its token. Ask for a new one.");
      return;
    }
    submit(
      form,
      async () => {
        await auth.confirmReset(token, field(form, "password"));
        show("done");
      },
      (message, err) => {
        // A rejected token is final — unknown, expired or already used — so stop
        // offering the form and point at a fresh link. Anything else (a 500, a
        // dead network) leaves the form up so the visitor can try again.
        if (err instanceof ApiError && err.status === 400) {
          fail(message);
          return;
        }
        showError(form, message);
      },
    );
  },

  /** verify-email: nothing to fill in, so the link acts as soon as it loads. */
  async "verify-email"(token) {
    if (!token) {
      fail("This link is missing its token. Ask for a new one.");
      return;
    }
    try {
      await auth.verify(token);
      show("done");
    } catch (err) {
      fail(messageFor(err));
    }
  },
};

function main() {
  const name = document.body.dataset.page;
  const form = document.querySelector("form[data-auth-form]");

  const tokenPage = tokenPages[name];
  if (tokenPage) {
    void tokenPage(tokenFromQuery(), form);
    return;
  }

  const formPage = formPages[name];
  if (formPage && form) formPage(form);
}

main();
