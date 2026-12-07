import { useEffect, useState } from "react";
import { paymentsApi } from "../api/endpoints";

// useSalesClosed returns the server's "sales closed" message (true if it sent
// none), or "" while purchases are open or the status is still unknown.
//
// This only shapes the page: the server refuses every new purchase itself while
// collections are closed (403 sales_closed), so a stale or failed status read
// can never let a purchase through. On a failed read the page behaves as open
// and the server's refusal is shown if it comes.
export function useSalesClosed() {
  const [closed, setClosed] = useState("");
  useEffect(() => {
    let live = true;
    paymentsApi.status()
      .then((s) => { if (live && s?.collections === "closed") setClosed(s.message || true); })
      .catch(() => {});
    return () => { live = false; };
  }, []);
  return closed;
}

// A sales_closed refusal from any purchase endpoint carries the same message.
export const isSalesClosed = (e) => e?.code === "sales_closed";
