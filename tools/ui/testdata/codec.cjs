const { chromium } = require("playwright-core"),
  fs = require("fs");
(async () => {
  let b = await chromium.launch({ channel: "chrome", headless: true });
  try {
    let p = await b.newPage();
    p.on("pageerror", console.error);
    await p.route("**/*", (r) =>
      r.request().url().endsWith("/")
        ? r.fulfill({
            contentType: "text/html",
            body: fs
              .readFileSync("page.html", "utf8")
              .replace("  autoOpen();", "window.test={startMSE,stopPlayback};"),
          })
        : r.fulfill({ json: {} }),
    );
    let sock;
    await p.routeWebSocket("**/api/mse", (s) => (sock = s));
    await p.goto("http://127.0.0.1:19899/");
    await p.evaluate(() => test.startMSE());
    await p.waitForTimeout(100);
    let groups = [];
    for (let f of require(process.env.CODEC_FIXTURES + "/frames.json")) {
      if (f.Header.OpCode === 1) groups.push([]);
      groups.at(-1).push(f);
    }
    if (groups.length !== 3) throw Error(groups.length);
    for (let [i, g] of groups.entries()) {
      for (let f of g) {
        let v = Buffer.from(f.Payload, "base64");
        sock.send(f.Header.OpCode === 1 ? v.toString() : v);
      }
      await p.waitForFunction(
        (w) =>
          document.querySelector("video").videoWidth === w &&
          document.querySelector("video").currentTime > 0.08,
        [320, 480, 640][i],
        { timeout: 4000 },
      );
      console.log("decoded", i);
    }
    await p.evaluate(() => test.stopPlayback());
    await p.waitForFunction(() => !document.querySelector("video").src);
    console.log("Stopped");
  } finally {
    await b.close();
  }
})();
