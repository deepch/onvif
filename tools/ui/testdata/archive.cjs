const { chromium } = require("playwright-core");
(async () => {
  const browser = await chromium.launch({ channel: "chrome" });
  try {
    const p = await browser.newPage();
    p.setDefaultTimeout(7500);
    p.on("pageerror", (e) => console.error(e));
    p.on("websocket", (s) =>
      s.on("framereceived", (f) => {
        if (typeof f.payload === "string") console.log(f.payload.slice(0, 100));
      }),
    );
    await p.goto(process.argv[2]);
    await p.waitForFunction(
      () => document.querySelector("#profile").value !== "",
    );
    await p.click("#open-inspect");
    await p.click("#history summary");
    await p.click("#find-recordings");
    await p.fill("#recordings input", "2026-01-02T03:10:00");
    await p.getByText("Play archive", { exact: true }).click();
    await p.waitForFunction(() => {
      const v = document.querySelector("#archive-player");
      return v.videoWidth === 320 && v.currentTime > 0.1;
    });
    await p.click("#stop-track");
    await p.click("#watch-metadata");
    await p.waitForFunction(() =>
      document.querySelector("#track-note").textContent.includes("Test/Motion"),
    );
    await p.click("#stop-track");
    console.log("UTC replay and split RTP metadata passed");
  } finally {
    await browser.close();
  }
})();
