const { chromium } = require("playwright-core");
(async () => {
  const browser = await chromium.launch({ channel: "chrome" });
  try {
    const p = await browser.newPage();
    p.setDefaultTimeout(5000);
    await p.goto(process.argv[2]);
    await p.fill("#username", "local");
    await p.fill("#password", "fixture");
    for (const addr of process.argv.slice(3)) {
      await p.fill("#address", addr);
      const ready = p.waitForResponse((r) => r.url().endsWith("/api/connect"));
      await p.click("#open");
      await ready;
      await p.waitForFunction(
        () => document.querySelector("#profile").value !== "",
      );
      await p.click("#open-inspect");
      if (!(await p.locator("#batch").evaluate((d) => d.open)))
        await p.click("#batch summary");
      await p.click("#batch-add");
      await p.waitForFunction(
        (host) =>
          document.querySelector("#batch-hosts").textContent.includes(host),
        new URL(addr).host,
      );
      if (addr === process.argv[3]) await p.keyboard.press("Escape");
    }
    await p.fill("#batch-value", "40");
    await p.click("#batch-preview");
    await p.waitForFunction(
      () =>
        document.querySelector("#batch-preview-text").textContent.split("→")
          .length === 3,
    );
    p.once("dialog", (d) => d.dismiss());
    await p.click("#batch-apply");
    p.once("dialog", (d) => d.accept());
    await p.click("#batch-apply");
    await p.waitForFunction(
      () =>
        document.querySelector("#batch-note").textContent ===
        "Camera 1 verified · Camera 2 verified",
    );
    await p.click("#batch-clear");
    await p.waitForFunction(() => document.querySelector("#batch-hosts").textContent === "");
    await p.keyboard.press("Escape");
    await p.click('[data-section="media2"]');
    await p.fill("#enc-bitrate", "2048");
    p.once("dialog", (d) => d.dismiss());
    await p.click("#enc-apply");
    p.once("dialog", (d) => d.accept());
    const saved = p.waitForResponse((r) => r.url().endsWith("/api/encoder"));
    await p.click("#enc-apply");
    const result = await saved;
    if (!result.ok()) throw Error(await result.text());
  } finally {
    await browser.close();
  }
})();
