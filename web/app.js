// Price helpers: backend uses integer cents; UI shows decimal.
const toPrice = (cents) => (cents / 100).toFixed(2);
const toCents = (val) => Math.round(parseFloat(val) * 100);

let currentInterval = "1s";

// --- Chart setup ---
const chartEl = document.getElementById("chart");
const chart = LightweightCharts.createChart(chartEl, {
  autoSize: true,
  layout: { background: { color: "#131722" }, textColor: "#d1d4dc" },
  grid: { vertLines: { color: "#1e222d" }, horzLines: { color: "#1e222d" } },
  timeScale: { timeVisible: true, secondsVisible: true },
});
const series = chart.addCandlestickSeries({
  upColor: "#089981", downColor: "#f23645",
  borderVisible: false, wickUpColor: "#089981", wickDownColor: "#f23645",
});
window.addEventListener("resize", () => chart.applyOptions({ width: chartEl.clientWidth, height: chartEl.clientHeight }));

// candle store per interval so toggling redraws from memory
const candles = { "1s": new Map(), "1m": new Map() };

function redraw() {
  const m = candles[currentInterval];
  const data = [...m.values()].sort((a, b) => a.time - b.time);
  series.setData(data);
}

function applyCandle(interval, c) {
  const candle = {
    time: c.time,
    open: c.open / 100, high: c.high / 100, low: c.low / 100, close: c.close / 100,
  };
  candles[interval].set(c.time, candle);
  if (interval === currentInterval) {
    series.update(candle);
  }
}

// --- Order book render ---
function renderBook(book) {
  const asks = document.getElementById("asks");
  const bids = document.getElementById("bids");
  // asks shown worst-to-best top-down so best ask sits next to spread
  asks.innerHTML = book.asks.slice().reverse()
    .map((l) => `<tr><td>${toPrice(l[0])}</td><td>${l[1]}</td></tr>`).join("");
  bids.innerHTML = book.bids
    .map((l) => `<tr><td>${toPrice(l[0])}</td><td>${l[1]}</td></tr>`).join("");
  const bestAsk = book.asks.length ? book.asks[0][0] : null;
  const bestBid = book.bids.length ? book.bids[0][0] : null;
  const spread = (bestAsk != null && bestBid != null) ? toPrice(bestAsk - bestBid) : "--";
  document.getElementById("spread").textContent = `spread ${spread}`;
}

// --- WebSocket ---
function connect() {
  const ws = new WebSocket(`ws://${location.host}/ws`);
  ws.onmessage = (e) => {
    const msg = JSON.parse(e.data);
    if (msg.type === "snapshot") {
      // initial connect: seed both interval stores from history, then redraw
      candles["1s"].clear();
      candles["1m"].clear();
      (msg.data.candles_1s || []).forEach((c) => applyCandle("1s", c));
      (msg.data.candles_1m || []).forEach((c) => applyCandle("1m", c));
      renderBook(msg.data.book);
      redraw();
    } else if (msg.type === "book") {
      renderBook(msg.data);
    } else if (msg.type === "trade") {
      document.getElementById("last-price").textContent = toPrice(msg.data.price);
    } else if (msg.type === "candle") {
      applyCandle(msg.data.interval, msg.data.candle);
    }
  };
  ws.onclose = () => setTimeout(connect, 1000); // auto-reconnect
}
connect();

// --- Interval toggle ---
document.querySelectorAll(".interval-toggle button").forEach((btn) => {
  btn.addEventListener("click", () => {
    document.querySelectorAll(".interval-toggle button").forEach((b) => b.classList.remove("active"));
    btn.classList.add("active");
    currentInterval = btn.dataset.interval;
    redraw();
  });
});

// --- Order submission ---
document.getElementById("order-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const side = document.querySelector('input[name="side"]:checked').value;
  const type = document.querySelector('input[name="type"]:checked').value;
  const quantity = parseInt(document.getElementById("quantity").value, 10);
  const body = { side, type, quantity, price: 0 };
  if (type === "limit") body.price = toCents(document.getElementById("price").value);
  const msgEl = document.getElementById("order-msg");
  try {
    const res = await fetch("/api/order", {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body),
    });
    msgEl.textContent = res.ok ? "已送出" : `錯誤:${await res.text()}`;
    msgEl.style.color = res.ok ? "#089981" : "#f23645";
  } catch (err) {
    msgEl.textContent = `連線錯誤:${err}`;
    msgEl.style.color = "#f23645";
  }
});
