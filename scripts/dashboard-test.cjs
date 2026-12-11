// Run only against the isolated Compose QA project. No linked account required.
const { execFileSync } = require("node:child_process");
const assert = require("node:assert/strict");
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || "playwright");
const admin = "http://127.0.0.1:8780";
const endpoint = "http://127.0.0.1:8781/mcp";
async function main() {
  const password = execFileSync(
    "docker",
    [
      "compose",
      "-p",
      "wamcpqa",
      "exec",
      "-T",
      "whatsapp",
      "cat",
      "store/admin.key",
    ],
    { encoding: "utf8" },
  ).trim();
  const browser = await chromium.launch();
  try {
    const page = await browser.newPage({
      viewport: { width: 1250, height: 940 },
    });
    page.setDefaultTimeout(5000);
    const errors = [];
    page.on("pageerror", (e) => errors.push(e.message));
    const invoke = (key, method, params = {}) =>
      fetch(endpoint, {
        method: "POST",
        headers: {
          Authorization: "Bearer " + key,
          "Content-Type": "application/json",
        },
        body: JSON.stringify({ id: 1, jsonrpc: "2.0", method, params }),
      });
    await page.goto(admin);
    await page.fill("#key", password);
    await page.click("#login button");
    await page.waitForSelector("#console");
    assert.equal(
      await page.textContent("#connection"),
      "Not linked",
      "Use a fresh, unpaired QA volume",
    );
    const name = "Fixture " + Date.now();
    await page.click("#add");
    await page.fill('[name="name"]', name);
    await page.selectOption('[name="role"]', "messenger");
    await page.check('[name="writes"]');
    await page.check('[name="events"]');
    await page.click("#save");
    await page.waitForSelector("#secret[open]");
    const key = await page.inputValue("#token");
    assert(key.length > 36);
    await page.click("#secret button.close");
    const list = async () => {
      const r = await invoke(key, "tools/list");
      assert.equal(r.status, 200);
      return (await r.json()).result.tools;
    };
    assert(
      (await list()).some(
        (t) => t.name === "send_file" && t.inputSchema.properties.media_base64,
      ),
    );
    assert(
      (await (await invoke(key, "events/list")).json()).result.events.length ===
        1,
    );
    assert.equal(
      (await invoke(key, "tools/call", { name: "get_status", arguments: {} }))
        .status,
      200,
    );
    await page.click("#refresh");
    const row = page.locator(".agent").filter({ hasText: name });
    await row.waitFor();
    await page.waitForSelector(".event");
    for (const width of [1250, 375]) {
      await page.setViewportSize({ width, height: 960 });
      assert(
        await page.evaluate(
          () => document.documentElement.scrollWidth <= innerWidth,
        ),
      );
      if (process.env.QA_SHOTS)
        await page.screenshot({
          path: process.env.QA_SHOTS + "/dashboard-" + width + ".png",
          fullPage: true,
        });
    }
    await row.getByText("Edit").click();
    await page.selectOption('[name="role"]', "reader");
    await page.click("#save");
    await page.locator("#edit").waitFor({ state: "hidden" });
    assert(!(await list()).some((t) => t.name === "send_file"));
    await row.getByText("Edit").click();
    page.once("dialog", (d) => d.accept());
    await page.click("#revoke");
    await row.waitFor({ state: "detached" });
    assert.equal((await invoke(key, "tools/list")).status, 401);
    await page.click("#logout");
    await page.waitForSelector("#login");
    assert.deepEqual(errors, []);
    console.log(
      "Passed login, role change, events, tools, revocation, sign out, desktop and mobile layout",
    );
  } finally {
    await browser.close();
  }
}
main().catch((e) => {
  console.error(e.message);
  process.exitCode = 1;
});
