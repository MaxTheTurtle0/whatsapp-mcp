// Standalone browser regression for a disposable unpaired local server.
// Intercept both synthetic HTTPS hosts. No requests go to a real provider.
const http = require("node:http");
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const { readFileSync } = require("node:fs");
const assert = require("node:assert/strict");
const crypto = require("node:crypto");
const origin = "https://wa.example.org";
const redirect = "https://provider.example.org/return";
const operator = "http://127.0.0.1:18780";
const agent = "http://127.0.0.1:18781";
const digest = (s) => crypto.createHash("sha256").update(s).digest("base64url");
async function main() {
  let session;
  async function api(name, body) {
    const headers = { "Content-Type": "application/json" };
    if (session) headers.Authorization = "Bearer " + session;
    const r = await fetch(operator + "/api/" + name, {
      method: body ? "POST" : "GET",
      headers,
      body: JSON.stringify(body),
    });
    assert.equal(r.status, 200);
    return r.json();
  }
  session = (await api("login", { key: readFileSync(process.argv[2], "utf8") })).session;
  const state = await api("status");
  assert(!state.paired && state.origin === origin);
  const name = "Synthetic browser " + Date.now();
  await api("save", { name, role: "reader" });
  const a = (await api("status")).agents.find((v) => v.name === name);
  const grant = (await api("connect", { id: a.id })).token;
  // Playwright routing only intercepts the first URL of a redirect chain.
  // Send the redirect to a loopback sink before returning it to Chromium.
  let callback;
  const sink = http.createServer((req, res) => {
    if (req.url.startsWith("/return?")) {
      callback = {
        code: new URL(req.url, "http://localhost").searchParams.has("code"),
        referrer: req.headers.referer,
      };
    }
    res.end("ok");
  });
  await new Promise((resolve) => sink.listen(0, "127.0.0.1", resolve));
  const browser = await chromium.launch();
  try {
    const page = await browser.newPage();
    let postedOrigin;
    await page.route("**/*", async (route) => {
      const req = route.request();
      const url = new URL(req.url());
      if (url.origin === origin && url.pathname === "/authorize") {
        const headers = await req.allHeaders();
        if (req.method() === "POST") postedOrigin = headers.origin;
        const response = await route.fetch({
          url: agent + url.pathname + url.search,
          maxRedirects: 0,
        });
        if (response.status() === 303) {
          const headers = response.headers();
          assert(headers.location.startsWith(redirect + "?"));
          headers.location = headers.location.replace(
            redirect,
            "http://127.0.0.1:" + sink.address().port + "/return",
          );
          return route.fulfill({ response, headers });
        }
        return route.fulfill({ response });
      }
      await route.abort();
    });
    const query = new URLSearchParams({
      response_type: "code",
      client_id: digest(redirect),
      redirect_uri: redirect,
      resource: origin + "/mcp",
      code_challenge_method: "S256",
      code_challenge: digest(crypto.randomBytes(32).toString("base64url")),
    });
    await page.goto(origin + "/authorize?" + query);
    await page.fill("input[name=grant]", grant);
    await Promise.all([page.waitForNavigation(), page.click("button")]);
    assert.equal(postedOrigin, origin);
    assert.deepEqual(callback, { code: true, referrer: undefined });
    console.log("Browser POST preserved Origin and the external callback received no Referer");
  } finally {
    sink.close();
    await browser.close();
    await api("revoke", { id: a.id });
    await api("logout", {});
  }
}
main().catch((e) => { console.error(e.message); process.exitCode = 1; });
