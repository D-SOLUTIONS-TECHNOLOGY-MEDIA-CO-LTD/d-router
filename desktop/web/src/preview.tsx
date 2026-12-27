// The interface with made-up data, to look at it without the app.
// preview.html?scenario=running&language=en&delay=0 shows one state without the picker.
import { useMemo, useState } from "react";
import { createRoot } from "react-dom/client";
import { fakeClient, scenarios, type Scenario } from "./api/fake";
import { App } from "./App";
import "./style.css";

const names: Record<Scenario, string> = {
  "first-open": "Mở lần đầu",
  running: "Đang chạy bình thường",
  "key-problem": "Key của một hãng bị từ chối",
  "all-failed": "Không model nào trả lời được",
  "port-busy": "Cổng bị chương trình khác dùng",
  "in-use": "D-Router đang chạy ở nơi khác",
  "waiting-keychain": "Đang chờ Keychain",
  "from-dmg": "Mở thẳng từ file cài đặt",
  refused: "Công cụ dùng key cũ",
  paused: "Đang tạm dừng",
};

const query = new URLSearchParams(location.search);
const fixed = scenarios.find((s) => s === query.get("scenario"));

function Preview() {
  const [scenario, setScenario] = useState<Scenario>(fixed ?? "first-open");
  const [round, setRound] = useState(0);
  const client = useMemo(
    () => fakeClient(scenario, { delay: Number(query.get("delay") ?? 1000), language: query.get("language") ?? "vi" }),
    [scenario, round],
  );
  return (
    <>
      {!fixed && (
        <div style={{ padding: "10px 24px", display: "flex", flexWrap: "wrap", gap: 10, alignItems: "center", background: "#13231e", color: "#e4ede9" }}>
          <label htmlFor="scenario">Bản xem trước, dữ liệu mẫu. Tình huống:</label>
          <select id="scenario" className="input" style={{ width: "auto", color: "#13231e", background: "#fff" }} value={scenario}
            onChange={(e) => setScenario(e.target.value as Scenario)}>
            {scenarios.map((s) => <option key={s} value={s}>{names[s]}</option>)}
          </select>
          <button type="button" className="link" style={{ color: "#4fca9d" }} onClick={() => setRound((n) => n + 1)}>Làm lại từ đầu</button>
        </div>
      )}
      <App key={`${scenario}-${round}`} client={client} />
    </>
  );
}

createRoot(document.getElementById("root")!).render(<Preview />);
