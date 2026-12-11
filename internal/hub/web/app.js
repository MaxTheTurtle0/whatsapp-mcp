"use strict";
const $ = (id) => document.getElementById(id);
const el = (tag, text, cls) => {
  const n = document.createElement(tag);
  if (text != null) n.textContent = text;
  if (cls) n.className = cls;
  return n;
};
const date = (n) =>
  new Date(n * 1000).toLocaleString(undefined, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
let state,
  editing,
  loading = false;
const form = $("form"),
  f = form.elements;
function warning(s) {
  $("error").textContent = s;
  $("error").hidden = !s;
}
function signedIn(ok) {
  $("login").hidden = ok;
  $("console").hidden = $("account").hidden = !ok;
  if (!ok) {
    sessionStorage.removeItem("wa_session");
    state = null;
    document.querySelectorAll("dialog[open]").forEach((d) => d.close());
    $("agents").replaceChildren();
    $("activity").replaceChildren();
  }
}
async function api(name, body) {
  const headers = {};
  const session = sessionStorage.getItem("wa_session");
  if (session) headers.Authorization = "Bearer " + session;
  if (body) headers["Content-Type"] = "application/json";
  const res = await fetch("/api/" + name, {
    method: body ? "POST" : "GET",
    headers,
    body: body ? JSON.stringify(body) : undefined,
    redirect: "error",
  });
  if (res.status === 401) {
    signedIn(false);
    if (name === "status") return null;
  }
  if (!res.ok) throw Error((await res.text()).trim() || "Request failed");
  return res.json();
}
function run(fn) {
  return async (e) => {
    try {
      warning("");
      await fn(e);
    } catch (err) {
      warning(err.message);
    }
  };
}
function action(text, fn, cls) {
  const b = el("button", text, cls);
  b.onclick = run(fn);
  return b;
}
function reveal(token, oauth) {
  $("secretTitle").textContent = oauth
    ? "One-time connection code"
    : "Agent key";
  $("secretNote").textContent = oauth
    ? "Enter this code on the authorisation page within five minutes."
    : "Copy this key now. Use it as a bearer token in your MCP client. It cannot be displayed again.";
  $("token").value = token;
  $("copy").textContent = "Copy";
  $("secret").showModal();
}
$("secret").onclose = () => {
  $("token").value = "";
};
$("copy").onclick = async () => {
  try {
    await navigator.clipboard.writeText($("token").value);
    $("copy").textContent = "Copied";
  } catch {
    $("token").select();
    $("copy").textContent = "Copy manually";
  }
};
function roleNote() {
  const r = f.role.value;
  $("roleNote").textContent = {
    reader: "Read messages and download media.",
    messenger:
      "Reader access plus messages, replies, files, reactions and marking chats read.",
    admin:
      "Messenger access plus editing and deleting messages in unrestricted mode. Dashboard management remains private.",
  }[r];
  f.writes.disabled = r === "reader" || state.readonly;
  if (f.writes.disabled) f.writes.checked = false;
}
function edit(a) {
  editing = a;
  form.reset();
  $("editorTitle").textContent = a ? "Edit agent" : "Add agent";
  $("save").textContent = a ? "Save changes" : "Create agent";
  $("revoke").hidden = !a;
  $("saveError").textContent = "";
  if (a) {
    for (const k of ["name", "role", "chats"]) f[k].value = a[k];
    for (const k of ["writes", "events"]) f[k].checked = a[k];
  }
  roleNote();
  $("edit").showModal();
}
f.role.onchange = roleNote;
form.onsubmit = async (e) => {
  e.preventDefault();
  $("save").disabled = true;
  try {
    const { token } = await api("save", {
      id: editing?.id,
      name: f.name.value.trim(),
      role: f.role.value,
      chats: f.chats.value.trim(),
      events: f.events.checked,
      writes: f.writes.checked,
    });
    $("edit").close();
    if (token) reveal(token, false);
    await refresh();
  } catch (err) {
    $("saveError").textContent = err.message;
  } finally {
    $("save").disabled = false;
  }
};
$("revoke").onclick = run(async () => {
  if (
    confirm(
      "Revoke " +
        editing.name +
        "? This cancels its credentials and subscriptions.",
    )
  ) {
    await api("revoke", { id: editing.id });
    $("edit").close();
    await refresh();
  }
});
function empty(node, title, detail) {
  const p = el("p", null, "emptyState");
  p.append(el("strong", title), document.createTextNode(detail));
  node.append(p);
}
function agents() {
  const list = $("agents");
  list.replaceChildren();
  if (!state.agents.length)
    empty(
      list,
      "No agents yet",
      "Create a reader first to test the connection without enabling sends.",
    );
  for (const a of state.agents) {
    const row = el("div", null, "agent"),
      title = el("div"),
      buttons = el("div", null, "buttons");
    const subs = state.subscriptions.filter((s) => s.agent === a.id);
    title.append(
      el("strong", a.name),
      el(
        "small",
        a.chats ? a.chats.split(",").length + " allowed chats" : "All chats",
      ),
    );
    if (state.origin)
      buttons.append(
        action(
          "Connect",
          async () => reveal((await api("connect", { id: a.id })).token, true),
          "quiet",
        ),
      );
    buttons.append(action("Edit", () => edit(a)));
    const access = el("div", a.role[0].toUpperCase() + a.role.slice(1));
    access.append(
      el(
        "small",
        a.writes && !state.readonly ? "Sending enabled" : "Read only",
      ),
    );
    row.append(
      title,
      access,
      el(
        "span",
        !a.events
          ? "Events off"
          : subs.some((x) => x.attempts)
            ? "Retrying delivery"
            : subs.length
              ? subs.length + " subscribed"
              : "Awaiting subscription",
      ),
      buttons,
    );
    list.append(row);
  }
}
function activity() {
  const box = $("activity");
  box.replaceChildren();
  const selected = $("filter").value;
  for (const a of state.activity.filter(
    (a) => !selected || a.agent === selected,
  )) {
    const row = el("div", null, "event");
    row.append(
      el("time", date(a.at)),
      el("div", a.agent),
      el("div", a.action),
      el(
        "span",
        a.outcome,
        ["ok", "accepted", "sent"].includes(a.outcome) ? "success" : "warning",
      ),
      el("small", a.ms + " ms"),
    );
    box.append(row);
  }
  if (!box.children.length)
    empty(
      box,
      "No recent activity",
      "Requests appear here without message text, arguments or credentials.",
    );
}
function render() {
  document
    .querySelector(".device")
    .classList.toggle("unpaired", !state.connected);
  $("version").textContent = state.version;
  $("connection").textContent = state.connected
    ? "Connected"
    : state.paired
      ? "Reconnecting"
      : "Not linked";
  $("since").textContent = state.connected
    ? "Since " + date(Date.parse(state.connection.since) / 1000)
    : state.paired
      ? "Waiting for WhatsApp"
      : "Scan a QR code to get started.";
  $("pair").textContent = state.paired ? "Device details" : "Link phone";
  $("endpoint").textContent = state.origin
    ? "MCP endpoint · " + state.origin + "/mcp"
    : "Local MCP · http://127.0.0.1:8781/mcp · OAuth disabled";
  const total = state.traffic.reduce((s, n) => s + n.total, 0);
  $("count").textContent = total.toLocaleString();
  const plot = $("plot");
  plot.replaceChildren();
  plot.setAttribute("aria-label", total + " operations in the last 24 hours");
  const max = Math.max(1, ...state.traffic.map((v) => v.total));
  const now = Math.floor(Date.now() / 3600000);
  for (let i = now - 24; i <= now; i++) {
    const n = state.traffic.find((v) => v.hour === i)?.total || 0;
    const b = el("i", null, n ? "" : "empty");
    b.style.height = (n / max) * 100 + "%";
    b.title = date(i * 3600) + " · " + n;
    plot.append(b);
  }
  const filter = $("filter"),
    previous = filter.value;
  filter.replaceChildren(new Option("All agents", ""));
  for (const name of new Set(state.activity.map((a) => a.agent)))
    filter.add(new Option(name, name));
  filter.value = previous;
  if (filter.selectedIndex < 0) filter.selectedIndex = 0;
  agents();
  activity();
  const days = (n) => (n ? n + " days" : "no expiry");
  $("diagnostics").replaceChildren(
    el(
      "p",
      "Messages · " +
        days(state.message_days) +
        "   /   Downloads · " +
        days(state.media_days) +
        "   /   Activity · 30 days",
    ),
  );
  for (const d of state.diagnostics)
    $("diagnostics").append(
      el(
        "p",
        d.kind.replaceAll("_", " ") +
          " · " +
          d.count +
          " · last seen " +
          date(d.last_at),
      ),
    );
  if (!state.diagnostics.length)
    $("diagnostics").append(
      el("p", "No sync or decryption errors recorded by this installation."),
    );
}
async function refresh() {
  if (loading) return;
  loading = true;
  try {
    const data = await api("status");
    if (data) {
      state = data;
      signedIn(true);
      render();
      warning("");
    }
  } finally {
    loading = false;
  }
}
$("pair").onclick = run(async (e) => {
  e.preventDefault();
  await api("pair", {});
  location.assign("/pair");
});
$("filter").onchange = activity;
$("add").onclick = () => edit(null);
$("refresh").onclick = run(refresh);
$("logout").onclick = run(async () => {
  await api("logout", {});
  signedIn(false);
});
$("login").onsubmit = run(async (e) => {
  e.preventDefault();
  const login = await api("login", { key: $("key").value });
  sessionStorage.setItem("wa_session", login.session);
  $("key").value = "";
  await refresh();
});
document
  .querySelectorAll(".close")
  .forEach((b) => (b.onclick = () => b.closest("dialog").close()));
run(refresh)();
setInterval(() => {
  if (state && !document.hidden && !document.querySelector("dialog[open]"))
    run(refresh)();
}, 15000);
