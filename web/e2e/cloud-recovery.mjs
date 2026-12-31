// Bringing an offline cloud computer back from the browser (docs/design/machine-cloud-ops.md "The web"), at a desktop
// width (1280) and a phone's (390), light and dark: the one button walks start, wait and reconnect to online; a refused
// start says why and is tried again; two windows, a lost answer, a slow start and one that fails after it was accepted
// never show a failure beside a button that waits; Reconnect pressed before the bindings are read waits for them, and leads to the panel once; a deleted server offers a new Agent, not a hand-off that cannot work; a server that runs without connecting is retried by its connection only; an
// unknown state is written as unknown; the work is reassigned to another computer. Saves a screenshot of each state.
//
//   MOCK_MACHINE_ALERTS=1 MOCK_MACHINE_CLOUD=1 MOCK_MANAGERS=1 PORT=<port> python3 scripts/mock/mock_hub.py &
//   (cd web && PERSONA_HUB_URL=http://127.0.0.1:<port> npx vite --port <web port> --strictPort --host 127.0.0.1 &)
//   node web/e2e/cloud-recovery.mjs http://127.0.0.1:<web port> <artifact directory> --hub http://127.0.0.1:<port> [--lang en|zh-Hans|ja] [--chromium <executable>]
//
// Everything is the fake hub's (scripts/mock/machine_cloud_mock.py): no provider is asked and no server is started.
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { chromium } from "playwright-core";

const args = process.argv.slice(2);
const flag = (name, fallback) => (args.includes(name) ? args[args.indexOf(name) + 1] : fallback);
const [base, out] = args;
const hub = flag("--hub");
const lang = flag("--lang", "en");
const executable = flag("--chromium");
if (!base || !out || !hub || ![base, hub].every((u) => ["127.0.0.1", "localhost"].includes(new URL(u).hostname))) {
  console.error("usage: node web/e2e/cloud-recovery.mjs <loopback web URL> <artifact directory> --hub <loopback mock URL> [--lang …] [--chromium …]");
  process.exit(2);
}
mkdirSync(out, { recursive: true });
const watchdog = setTimeout(() => { console.log("VERDICT TIMEOUT cloud recovery"); process.exit(2); }, 900_000);
const failures = [];
const check = (ok, what, detail = "") => {
  console.log(`${ok ? "ok  " : "FAIL"} ${what}${detail ? `: ${detail}` : ""}`);
  if (!ok) failures.push(what);
};
const mock = async (query = "") => (await fetch(`${hub}/mock/machine_cloud${query}`)).json();
const browser = await chromium.launch(executable ? { executablePath: executable, headless: true } : { channel: "chrome", headless: true });

async function open(theme, width, path) {
  const phone = width < 600;
  const context = await browser.newContext({ viewport: { width, height: phone ? 844 : 860 }, deviceScaleFactor: phone ? 2 : 1, hasTouch: phone });
  await context.addInitScript(([t, l]) => {
    localStorage.setItem("persona.theme", t);
    localStorage.setItem("persona.language", l);
    localStorage.setItem("persona.machines.view", "cards");
  }, [theme, lang]);
  const page = await context.newPage();
  const errors = [];
  page.on("pageerror", (e) => errors.push(String(e)));
  await page.goto(`${base}/settings?token=mock`);
  await page.waitForSelector("aside, nav");
  await page.goto(`${base}${path}`);
  return { context, page, errors };
}
const RECONNECT = /^(Reconnect|重新连接|再接続)$/;
const steps = (page) => page.$$eval("[data-testid=cloud-steps] [data-step]", (l) => l.map((e) => e.dataset.state).join(" "));
const reach = (page, want) => page.waitForFunction((w) => [...document.querySelectorAll("[data-testid=cloud-steps] [data-step]")].map((e) => e.dataset.state).join(" ") === w, want, { timeout: 25_000 }).then(() => true, () => false);
const text = (page, id) => page.locator(`[data-testid=${id}]`).first().innerText();
/** Text cut off sideways, a button on two lines, or a page wider than the screen. */
const overflow = (page) => page.evaluate(() => {
  const root = document.querySelector("[data-testid=cloud-offline], [data-testid=cloud-section]");
  const wide = [...root.querySelectorAll("*")].filter((e) => e.getBoundingClientRect().right > innerWidth + 1).length;
  const tall = [...root.querySelectorAll("button")].filter((b) => b.getBoundingClientRect().height > 48).length;
  return wide + tall + (document.documentElement.scrollWidth > innerWidth + 1 ? 1 : 0);
});

try {
  for (const theme of ["light", "dark"]) {
    for (const width of [1280, 390]) {
      const tag = `${width}-${theme}`;
      const shot = (page, name) => page.screenshot({ path: join(out, `${name}-${tag}.png`) });
      {
        // from the list: the card's Reconnect opens the sheet, one press brings the computer back
        await mock("?scenario=ok&speed=5");
        const { context, page, errors } = await open(theme, width, "/machines");
        const card = page.locator("[data-machine-card]").filter({ has: page.locator("h2", { hasText: "Cloud Studio" }) });
        await card.locator("button", { hasText: RECONNECT }).click({ timeout: 20_000 });
        await page.waitForSelector("[data-testid=cloud-recover]");
        const primaries = await page.$$eval("[data-testid=alert-sheet] button", (l) => l.filter((b) => /(^| )bg-ink( |$)/.test(b.className)).length);
        check(primaries === 1, `${tag}: the sheet has one primary button`, String(primaries));
        check(await steps(page) === "todo todo todo", `${tag}: three steps, none begun`);
        check(await page.locator("[data-testid=cloud-targets] [data-target]").count() === 3, `${tag}: computers that can take the work are listed`);
        check(await overflow(page) === 0, `${tag}: nothing overflows the sheet`);
        await shot(page, "1-ready");
        await page.locator("[data-testid=cloud-recover]").click();
        check(await reach(page, "done current todo"), `${tag}: waits for the server`);
        await shot(page, "2-starting");
        check(await reach(page, "done done current"), `${tag}: then for the connection`, await steps(page));
        check((await text(page, "cloud-power")) !== (await text(page, "cloud-connection")), `${tag}: power and connection are said apart`);
        await shot(page, "3-connecting");
        check(await reach(page, "done done done"), `${tag}: the computer is back`, await steps(page));
        check(await page.locator("[data-testid=cloud-recover]").count() === 0, `${tag}: nothing left to press`);
        check(await page.locator("[data-testid=offline-checklist]").count() === 0, `${tag}: and nothing says it is offline`);
        await shot(page, "4-back");
        const { requests } = await mock();
        check(JSON.stringify(requests) === JSON.stringify([{ action: "start", confirm: true, reconnect: true }]), `${tag}: exactly one start was asked`, JSON.stringify(requests));
        check(errors.length === 0, `${tag}: no page errors`, errors.join("; "));
        await context.close();
      }
      {
        // from the computer's page: Reconnect leads to the panel; refused, then tried again
        await mock("?scenario=no_capacity&speed=2");
        const { context, page, errors } = await open(theme, width, "/machines/nas");
        await page.locator("main button, button", { hasText: RECONNECT }).first().click({ timeout: 20_000 });
        await page.locator("[data-testid=cloud-recover]").click({ timeout: 20_000 });
        check(await reach(page, "failed todo todo"), `${tag}: a refused start fails its own step`);
        check(/capacity|容量/i.test(await text(page, "cloud-why")), `${tag}: with the reason`);
        check(await page.locator("[data-step=request] [data-testid=cloud-why]").count() === 1, `${tag}: on that step`);
        await page.locator("[data-testid=cloud-section]").scrollIntoViewIfNeeded();
        await shot(page, "5-refused");
        await page.locator("[data-testid=cloud-recover]").click();
        check(await reach(page, "done done done"), `${tag}: the same button tries again and gets there`, await steps(page));
        check(errors.length === 0, `${tag}: no page errors`, errors.join("; "));
        await context.close();
      }
      if (tag === "1280-light" || tag === "390-dark") {
        // the states that contradict each other when a press and the server's own way differ
        const consistent = (page) => page.evaluate(() => {
          const wait = document.querySelector("[data-testid=cloud-next]")?.dataset.next === "wait";
          return !(wait && document.querySelector("[data-testid=cloud-steps] [data-state=failed]"));
        });
        const cut = (page) => page.evaluate(() => [...document.querySelectorAll("[data-testid=cloud-status] *, [data-testid=cloud-next] *")]
          .filter((e) => { const s = getComputedStyle(e); return s.overflow !== "visible" && (e.scrollWidth > e.clientWidth + 1 || e.scrollHeight > e.clientHeight + 1) && e.innerText?.trim(); }).length);
        const panel = async (query) => {
          await mock(query);
          const opened = await open(theme, width, "/machines/nas/management");
          await opened.page.waitForSelector("[data-testid=cloud-recover]", { timeout: 20_000 });
          return opened;
        };
        const show = async (page, name) => {
          await page.locator("[data-testid=cloud-section]").scrollIntoViewIfNeeded();
          await shot(page, name);
        };
        {
          const a = await panel("?scenario=ok&speed=6");
          const b = await open(theme, width, "/machines/nas/management");
          await b.page.waitForSelector("[data-testid=cloud-next][data-next=start]", { timeout: 20_000 });
          check(await cut(a.page) === 0, `${tag}: no word of the panel is cut off`);
          check(!/[a-z]{4,} [a-z]{3,} [a-z]{2,}/.test(lang === "zh-Hans" ? (await text(a.page, "cloud-section")).replace(/~\S+/g, "") : ""), `${tag}: no English sentence in the Chinese panel`);
          await a.page.locator("[data-testid=cloud-recover]").click();
          await reach(a.page, "done current todo");
          await b.page.locator("[data-testid=cloud-recover]").click();
          check(await reach(b.page, "done current todo"), `${tag}: two windows: the second one follows the first one's start`, await steps(b.page));
          check(await consistent(b.page), `${tag}: two windows: no failure beside a waiting button`);
          await show(b.page, "9-second-window");
          check(await reach(b.page, "done done done") && await reach(a.page, "done done done"), `${tag}: two windows: both see it back`);
          await a.context.close();
          await b.context.close();
        }
        {
          const { context, page } = await panel("?scenario=lost&speed=5");
          await page.locator("[data-testid=cloud-recover]").click();
          check(await reach(page, "done current todo"), `${tag}: a lost answer: the start that went through is followed`, await steps(page));
          check(await reach(page, "done done done"), `${tag}: a lost answer: connects by itself once it runs`, await steps(page));
          const seen = await mock();
          check(seen.requests.length === 1 && seen.reconnects === 1, `${tag}: a lost answer: one start, one reconnect`, JSON.stringify(seen));
          await context.close();
        }
        {
          const { context, page } = await panel("?scenario=lost_late&speed=6");
          await page.locator("[data-testid=cloud-recover]").click();
          check(await reach(page, "done current todo"), `${tag}: a lost answer: looked at again until the server shows it`, await steps(page));
          check(await reach(page, "done done done") && (await mock()).requests.length === 1, `${tag}: a lost answer: and no second start`, await steps(page));
          await context.close();
        }
        for (const scenario of ["missing", "not_installed"]) {
          const { context, page } = await panel(`?scenario=${scenario}`);
          await page.waitForSelector("[data-testid=cloud-targets] [data-target]", { timeout: 20_000 });
          const offered = await page.locator("[data-testid=cloud-section] [data-testid=handoff]").count();
          check(offered === (scenario === "missing" ? 0 : 1), `${tag}: ${scenario}: ${scenario === "missing" ? "no hand-off that would fail" : "not taken for a deleted server"}`);
          await show(page, `13-${scenario}`);
          await context.close();
        }
        {
          const { context, page } = await panel("?scenario=slow&speed=4");
          await page.locator("[data-testid=cloud-recover]").click();
          await page.waitForFunction(() => /还在启动|still starting|まだ起動中/.test(document.querySelector("[data-testid=cloud-next-line]")?.textContent ?? ""), null, { timeout: 20_000 });
          check(await steps(page) === "done current todo" && await consistent(page), `${tag}: a slow start is slow, not failed`, await steps(page));
          await show(page, "10-slow");
          check(await reach(page, "done done done"), `${tag}: a slow start still ends online from one press`, await steps(page));
          await context.close();
        }
        {
          const { context, page } = await panel("?scenario=falls_back&speed=5");
          await page.locator("[data-testid=cloud-recover]").click();
          check(await reach(page, "done failed todo"), `${tag}: a start that fails after it was accepted fails its step`, await steps(page));
          check(/No machines of this type/.test(await text(page, "cloud-quota")) && !/on_start/.test(await text(page, "cloud-why")), `${tag}: the reason is in the provider's notes, and no other note passes for it`);
          await show(page, "11-fell-back");
          await page.locator("[data-testid=cloud-recover]").click();
          check(await reach(page, "done done done"), `${tag}: and is started again on the same button`, await steps(page));
          await context.close();
        }
        {
          await mock("?scenario=gone");
          const { context, page } = await open(theme, width, "/machines/nas/management");
          await page.waitForSelector("[data-testid=cloud-next][data-next=none]", { timeout: 20_000 });
          check(await page.locator("[data-testid=cloud-section] [data-testid=handoff]").count() === 0, `${tag}: a deleted server offers no hand-off that would fail`);
          check(await page.locator("[data-testid=cloud-targets] [data-target] button").count() === 3, `${tag}: but a new Agent on the computers that are available`);
          await show(page, "12-gone");
          await context.close();
        }
      }
      {
        // Reconnect pressed while the bindings are still being read, on the card, in the sheet and on the computer's page
        for (const place of ["card", "sheet", "page"]) {
          await mock("?scenario=ok&speed=5");
          const { context, page } = await open(theme, width, "/settings");
          let release = () => {};
          const held = new Promise((r) => { release = r; });
          await page.route("**/extensions/-/cloud/bindings*", async (r) => { await held; await r.continue(); });
          await page.addInitScript(() => {
            window.__shown = 0;
            const real = Element.prototype.scrollIntoView;
            Element.prototype.scrollIntoView = function (...a) { if (this.dataset?.testid === "cloud-section") window.__shown++; return real.apply(this, a); };
          });
          await page.goto(`${base}/machines${place === "page" ? "/nas" : ""}`);
          const card = page.locator("[data-machine-card]").filter({ has: page.locator("h2", { hasText: "Cloud Studio" }) });
          if (place === "card") await card.locator("button", { hasText: RECONNECT }).click({ timeout: 20_000 });
          else if (place === "page") await page.locator("button", { hasText: RECONNECT }).first().click({ timeout: 20_000 });
          else {
            await card.locator("[data-alert=offline]").first().click({ timeout: 20_000 });
            await page.locator("[data-testid=reconnect]").click();
          }
          await page.waitForTimeout(500); // long enough for a request that must not be made
          check((await mock()).reconnects === 0, `${tag}: ${place}: nothing is asked before the bindings are read`);
          if (place !== "sheet") await shot(page, `13-held-${place}`);
          release();
          check(await page.waitForSelector("[data-testid=cloud-recover]", { timeout: 20_000 }).then(() => true, () => false), `${tag}: ${place}: then the cloud panel opens`);
          check((await mock()).reconnects === 0, `${tag}: ${place}: and the plain reconnect was never asked`);
          if (place === "page") {
            // the dev server draws in StrictMode, where one mount may scroll twice: only the difference counts
            const shown = () => page.evaluate(() => window.__shown);
            await page.waitForFunction(() => window.__shown > 0, null, { timeout: 5_000 }).catch(() => {});
            const once = await shown();
            await page.goBack();
            await page.waitForSelector("[data-testid=cloud-section]", { state: "detached" });
            await page.goForward();
            await page.waitForSelector("[data-testid=cloud-recover]");
            await page.waitForTimeout(500); // long enough for a scroll that must not come
            check(once > 0 && await shown() === once, `${tag}: back in Management without a press, the page does not scroll again`, `${once} then ${await shown()}`);
            await page.locator("button", { hasText: RECONNECT }).first().click();
            check(await page.waitForFunction((n) => window.__shown > n, once, { timeout: 5_000 }).then(() => true, () => false), `${tag}: a new press does`);
          }
          await context.close();
        }
      }
      for (const kind of ["link", "ssh"]) {
        // what to look at depends on how Persona reaches the computer
        await mock(`?scenario=never_connects&speed=1&kind=${kind}`);
        const { context, page } = await open(theme, width, "/machines/nas/management");
        await page.locator("[data-testid=cloud-recover]").click({ timeout: 20_000 });
        check(await reach(page, "done done failed"), `${tag}: ${kind}: the connection fails`, await steps(page));
        const line = await text(page, "cloud-next-line");
        check(line.includes("Persona Link") === (kind === "link"), `${tag}: ${kind}: the next step names Persona Link only where there is one`, line);
        await page.locator("[data-testid=cloud-section]").scrollIntoViewIfNeeded();
        check(await overflow(page) === 0, `${tag}: ${kind}: nothing overflows`);
        await shot(page, `14-failed-${kind}`);
        await context.close();
      }
      {
        // it runs but never connects: only the connection is retried
        await mock("?scenario=never_connects&speed=1");
        const { context, page } = await open(theme, width, "/machines/nas/management");
        await page.locator("[data-testid=cloud-recover]").click({ timeout: 20_000 });
        check(await reach(page, "done done failed"), `${tag}: a missing connection fails the last step`, await steps(page));
        await page.locator("[data-testid=cloud-section]").scrollIntoViewIfNeeded();
        await shot(page, "6-not-connected");
        await page.locator("[data-testid=cloud-recover]").click();
        check(await reach(page, "done done done"), `${tag}: retrying the connection brings it back`, await steps(page));
        const seen = await mock();
        check(seen.requests.length === 1 && seen.reconnects === 1, `${tag}: without starting the server again`);
        await context.close();
      }
      {
        // unknown, and the hand-off
        await mock("?scenario=unknown");
        const { context, page } = await open(theme, width, "/machines/nas/management");
        await page.waitForSelector("[data-testid=cloud-next][data-next=check]", { timeout: 20_000 });
        check(await page.locator("[data-testid=cloud-power] [data-cloud-state=unknown]").count() === 1, `${tag}: an unknown state is written as unknown`);
        await shot(page, "7-unknown");
        await page.locator("[data-testid=handoff]").click();
        await page.waitForSelector("[data-testid=handoff-targets] [data-eligible=true]");
        await shot(page, "8-reassign");
        const posted = page.waitForRequest((r) => r.url().includes("/assistant/machine-handoffs") && r.method() === "POST");
        await page.locator("[data-testid=handoff-next]").click();
        await page.locator("[data-testid=handoff-confirm]").click();
        const body = (await posted).postDataJSON();
        check(body.source_machine_id === "nas" && body.target_machine_id !== "nas" && body.session_ids.length === 2, `${tag}: the work is reassigned to another computer`, body.target_machine_id);
        await context.close();
      }
    }
  }
} catch (e) {
  check(false, "the run finished", String(e?.stack ?? e));
} finally {
  await browser.close();
  clearTimeout(watchdog);
}
console.log(failures.length ? `VERDICT FAIL cloud recovery (${failures.length}): ${failures.join("; ")}` : "VERDICT PASS cloud recovery");
process.exit(failures.length ? 1 : 0);
