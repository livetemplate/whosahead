// Keeps a running game clock moving between updates from the server. The
// server sends when the clock started, not each second; this script works out
// the time from that, corrected for the difference between the server's
// clock and this device's.
(() => {
    let offset = 0;
    let seenNow = "";
    const pad = (n) => String(n).padStart(2, "0");
    setInterval(() => {
        const el = document.getElementById("clock");
        if (!el) return;
        const start = Number(el.dataset.start);
        if (!start) return; // stopped: the server's text stands
        if (el.dataset.now !== seenNow) {
            seenNow = el.dataset.now;
            offset = Number(seenNow) - Date.now();
        }
        const length = Number(el.dataset.length);
        const up = el.dataset.up === "true";
        let elapsed = Math.max(0, Date.now() + offset - start);
        if (!up) elapsed = Math.min(elapsed, length);
        const seconds = up ? Math.floor(elapsed / 1000) : Math.ceil((length - elapsed) / 1000);
        const text = pad(Math.floor(seconds / 60)) + ":" + pad(seconds % 60);
        if (el.textContent !== text) el.textContent = text;
    }, 100);
})();
