// Browser checks of assets/js/bluebird.js, started by browser_test.go.
// Usage: node browser.cjs <url of the app> <url of another site> <url of the app with CSP>
const { chromium } = require("playwright");
const [app, evil, strict] = process.argv.slice(2);
const failures = [];
const check = (name, ok, detail) => ok || failures.push(name + (detail === undefined ? "" : ": " + JSON.stringify(detail)));

(async () => {
  const browser = await chromium.launch();
  const open = async (url) => {
    const page = await (await browser.newContext()).newPage();
    page.setDefaultTimeout(5000);
    page.errors = [];
    page.on("pageerror", (e) => page.errors.push(e.message));
    await page.goto(url);
    return page;
  };
  const tests = {
    async "a redirect to another site never puts its HTML in our page"() {
      const page = await open(app + "/");
      const inserted = await page.evaluate(async () => {
        await Bluebird.renderPartial("/to-evil", "#box");
        return [document.querySelector("#box").innerHTML, window.pwned];
      });
      check("renderPartial", !/evil/.test(inserted[0]) && !inserted[1], inserted);
      const page2 = await open(app + "/");
      await page2.click("#to-evil");
      await page2.waitForURL(evil + "/**");
      check("navigate", new URL(page2.url()).origin === evil, page2.url());
    },
    async "the CSRF token stays in this site"() {
      const page = await open(app + "/");
      const got = await page.evaluate(async (evil) => {
        const other = await (await fetch(evil + "/headers")).json();
        await Http(evil + "/headers", "POST", { a: 1 }).catch(() => {});
        return [other, await (await fetch(evil + "/last")).json()];
      }, evil);
      check("sent to another origin", !JSON.stringify(got[1]).toLowerCase().includes("x-csrf-token"), got[1]);
      const own = await page.evaluate(() => Http("/headers", "POST", { a: 1 }));
      check("not sent to our own", JSON.stringify(own).toLowerCase().includes("x-csrf-token"), own);
    },
    async "redirects sent by the server"() {
      const page = await open(app + "/");
      await page.click("#js-redirect button");
      await page.waitForTimeout(300);
      check("javascript: was run", !(await page.evaluate(() => window.pwned)));
      await page.click("#evil-redirect button");
      await page.waitForURL(evil + "/**");
    },
    async "the scripts of a page see its own address"() {
      const page = await open(app + "/");
      await page.click("#to-second");
      await page.waitForFunction(() => window.seenPath);
      check("location", (await page.evaluate(() => window.seenPath)) === "/second", await page.evaluate(() => window.seenPath));
    },
    async "data-confirm protects every form"() {
      const page = await open(app + "/");
      for (const id of ["#native", "#declarative"]) {
        await page.click(id + " button");
        const dialog = page.locator("dialog[open]");
        await dialog.waitFor();
        check(id + " has a text", (await dialog.innerText()).includes("Are you sure?"), await dialog.innerText());
        await page.keyboard.press("Escape");
        await page.waitForTimeout(150);
        check(id + " was sent without confirming", (await page.evaluate(() => fetch("/count").then((r) => r.text()))) === "0");
      }
      await page.click("#native button");
      await page.locator("dialog[open] button").last().click();
      await page.waitForURL(app + "/count");
      check("confirmed", (await page.innerText("body")) === "1", await page.innerText("body"));
    },
    async "a toast survives the redirect that follows it"() {
      const page = await open(app + "/");
      await page.click("#saved button");
      await page.waitForFunction(() => location.pathname === "/other-layout");
      check("toast", (await page.innerText("body")).includes("Saved!"), await page.innerText("body"));
    },
    async "back, forward and anchors"() {
      const page = await open(app + "/long");
      const loads = [];
      page.on("request", (r) => r.resourceType() === "fetch" && loads.push(r.url()));
      await page.click("#to-end");
      await page.waitForTimeout(350);
      const y = await page.evaluate(() => scrollY);
      check("anchor", y > 1000, y);
      await page.goBack();
      await page.waitForTimeout(300);
      check("an anchor asked the page again", loads.length === 0, loads);
      await page.evaluate(() => scrollTo(0, 700));
      await page.waitForTimeout(400);
      await page.evaluate(() => Bluebird.navigate("/second"));
      await page.waitForFunction(() => location.pathname === "/second");
      await page.goBack();
      await page.waitForFunction(() => document.querySelector("#to-end"));
      await page.waitForTimeout(500);
      const back = await page.evaluate(() => scrollY);
      check("scroll after Back", Math.abs(back - 700) < 5, back);
      await page.evaluate(() => scrollTo(0, 0));
      await page.evaluate(() => Bluebird.navigate("/long#%E0%A4%A")); // invalid
      await page.waitForTimeout(300);
      check("errors", page.errors.length === 0, page.errors);
    },
    async "one-time code"() {
      const page = await open(app + "/");
      const boxes = page.locator("#otp input:not([type=hidden])");
      await boxes.first().fill("123456"); // as the phone does
      check("autofill", (await page.inputValue("#otp input[name=code]")) === "123456", await page.inputValue("#otp input[name=code]"));
      check("one digit per box", (await boxes.first().inputValue()) === "1", await boxes.first().inputValue());
      check("names", (await boxes.nth(1).getAttribute("aria-label")) === "Digit 2 / 6", await boxes.nth(1).getAttribute("aria-label"));
    },
    async "field names that JavaScript already uses"() {
      const page = await open(app + "/");
      await page.click("#odd button");
      await page.waitForFunction(() => window.oddReply);
      const got = await page.evaluate(() => window.oddReply);
      check("fields", got.constructor === "a" && got.id === "b", got);
    },
    async "the table stays on its page after a delete"() {
      const page = await open(app + "/");
      await page.evaluate(() => {
        const t = document.querySelector("[data-bb-datatable]")._bbDatatable;
        t.currentPage = 2;
        t.updateTable();
        t.options.data = t.options.data.filter((r) => r.id !== 12);
        t.applyFilter(true);
      });
      const text = await page.innerText("[data-bb-datatable]");
      check("page 2", text.includes("row-11") && !text.includes("row-1\n"), text);
      check("translated", !text.includes("Buscar"), text);
    },
    async "buttons without inline code"() {
      const page = await open(strict + "/");
      await page.click("#palette");
      await page.locator("dialog[open], [role=dialog]").first().waitFor();
      check("palette", true);
    },
    async "a strict Content-Security-Policy"() {
      const page = await open(strict + "/");
      const blocked = [];
      page.on("console", (m) => /Content Security Policy|violates/.test(m.text()) && blocked.push(m.text()));
      check("bluebird.js is blocked", await page.evaluate(() => typeof Bluebird === "object"));
      await page.click("#to-second");
      await page.waitForFunction(() => location.pathname === "/second");
      await page.waitForTimeout(200);
      check("the script of the new page did not run", (await page.evaluate(() => window.seenPath)) === "/second", blocked);
      check("a script without nonce ran", !(await page.evaluate(() => window.injected)));
    },
    async "live connections of a removed element"() {
      const page = await open(app + "/");
      await page.waitForFunction(() => document.querySelector("#live").textContent !== "");
      await page.evaluate(() => {
        window.live = document.querySelector("#live")._bbSSE;
        document.querySelector("#live").remove();
      });
      await page.waitForFunction(() => window.live.closed, null, { timeout: 3000 });
    },
  };
  await Promise.all(
    Object.entries(tests).map(async ([name, fn]) => {
      try {
        await fn();
      } catch (e) {
        failures.push(name + ": " + String(e.message).split("\n").slice(0, 3).join(" "));
      }
    })
  );
  await browser.close();
  failures.forEach((f) => console.log("FAIL " + f));
  console.log("ran " + Object.keys(tests).length);
})().catch((e) => {
  console.log("FAIL " + e.stack);
  process.exit(1);
});
