import { createRoot } from "react-dom/client";
import { wailsClient } from "./api/wails";
import { App } from "./App";
import "./style.css";

createRoot(document.getElementById("root")!).render(<App client={wailsClient} />);
