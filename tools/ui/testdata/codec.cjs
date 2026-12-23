const { chromium } = require("playwright-core"),
  fs = require("fs");
(async () => {
  let b = await chromium.launch({ channel: "chrome", headless: true });
  try {
    let p = await b.newPage();
    const errors = [];
    p.on("pageerror", (e) => errors.push(e));
    await p.route("**/*", (r) =>
      r.request().url().endsWith("/")
        ? r.fulfill({
            contentType: "text/html",
            body: fs
              .readFileSync("page.html", "utf8")
              .replace(
                "  autoOpen();",
                "window.test={startMSE,stopPlayback};connected=true;renderProfiles([{token:'p',service:'media'}]);",
              ),
          })
        : r.fulfill({
            json: { summary: { Profiles: 1, Imaging: true }, generation: 1 },
          }),
    );
    let sock,
      connections = 0;
    await p.routeWebSocket("**/api/mse", (s) => {
      sock = s;
      connections++;
    });
    await p.goto("http://127.0.0.1:19899/");
    await p.evaluate(() => test.startMSE());
    for (let i = 0; i < 100 && !sock; i++) await p.waitForTimeout(50);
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
          document.querySelector("#video").videoWidth === w &&
          document.querySelector("#video").currentTime > 0.08,
        [320, 480, 640][i],
        { timeout: 4000 },
      );
      console.log("decoded", i);
    }
    await p.waitForFunction(
      () => document.querySelector("#video").webkitAudioDecodedByteCount > 0,
      undefined,
      { timeout: 3000 },
    );
    console.log("AAC decoded");
    await sock.close();
    for (let i = 0; i < 50 && connections < 2; i++) await p.waitForTimeout(100);
    if (connections !== 2) throw Error("reconnect failed");
    await sock.close();
    await p.waitForFunction(
      () =>
        document
          .querySelector("#stage-text")
          .textContent.includes("Reconnecting"),
      undefined,
      { timeout: 1000 },
    );
    await p.click("#play");
    await p.waitForTimeout(1500);
    if (connections !== 2) throw Error("Stop failed to cancel retry");
    await p.click("#open-inspect");
    await p.click("#baseline");
    await p.click("#adjust summary");
    await p.check("#image-profiles input");
    await p.fill("#image-value", "30");
    p.once("dialog", (d) => d.dismiss());
    await p.click("#image-apply");
    if (errors.length) throw errors[0];
    console.log(
      "Reconnect, Stop during retry, diagnostics and canceled edit passed",
    );
    await p.waitForFunction(() => !document.querySelector("#video").src);
    console.log("Stopped");
  } finally {
    await b.close();
  }
})();
