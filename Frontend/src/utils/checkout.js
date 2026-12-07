let loadingSdk;

export function loadRazorpay() {
  if (window.Razorpay) return Promise.resolve(window.Razorpay);
  if (!loadingSdk) {
    loadingSdk = new Promise((resolve, reject) => {
      const script = document.createElement("script");
      script.src = "https://checkout.razorpay.com/v1/checkout.js";
      script.async = true;
      script.onerror = () => {
        script.remove();
        reject(new Error("Razorpay Checkout could not load. Check your connection and try again."));
      };
      script.onload = () => window.Razorpay ? resolve(window.Razorpay) : script.onerror();
      document.head.appendChild(script);
    }).finally(() => { loadingSdk = undefined; });
  }
  return loadingSdk;
}

// Prefill spares the buyer retyping details Razorpay asks for. It is a
// convenience only: the buyer can still edit both fields in the popup, and
// neither the order nor its server-side verification depends on them.
export function buyerPrefill(buyer) {
  const prefill = {};
  const name = typeof buyer?.displayName === "string" ? buyer.displayName.trim() : "";
  if (name) prefill.name = name;
  const phone = typeof buyer?.phone === "string" ? buyer.phone.replace(/\D/g, "") : "";
  if (/^[6-9]\d{9}$/.test(phone)) prefill.contact = "+91" + phone;
  return prefill;
}

async function collectProof(order, description, buyer) {
  const orderId = order.orderRef || order.providerRef;
  if (!order.keyId?.startsWith("rzp_test_") || !orderId ||
      !Number.isSafeInteger(order.amountPaise) || order.amountPaise <= 0) {
    throw new Error("The server returned an invalid Razorpay test order.");
  }
  const Razorpay = await loadRazorpay();
  return new Promise((resolve, reject) => {
    const checkout = new Razorpay({
      name: "IIG StageX",
      description,
      key: order.keyId,
      order_id: orderId,
      amount: order.amountPaise,
      currency: order.currency || "INR",
      prefill: buyerPrefill(buyer),
      theme: { color: "#6c5ce7" },
      retry: { enabled: false },
      modal: { ondismiss: () => reject(new Error("Checkout closed. You can retry this order.")) },
      handler: response => {
        if (response?.razorpay_order_id !== orderId ||
            !response.razorpay_payment_id || !response.razorpay_signature) {
          reject(new Error("Razorpay returned incomplete or mismatched payment details."));
          return;
        }
        resolve({
          razorpayOrderId: response.razorpay_order_id,
          razorpayPaymentId: response.razorpay_payment_id,
          razorpaySignature: response.razorpay_signature,
        });
      },
    });
    checkout.on("payment.failed", response => {
      reject(new Error(response?.error?.description || "Test payment failed. Please try again."));
    });
    checkout.open();
  });
}

// A signed callback belongs to one server order. Keep it until the server
// acknowledges it, so a verification retry never initiates a second payment.
// `buyer` is the signed-in family ({ displayName, phone }); optional.
export function createCheckout(order, description, buyer) {
  let signedProof;
  let inFlight;
  async function settle(verify, mockSuccess) {
    if (order.provider === "mock") {
      if (typeof mockSuccess !== "boolean") throw new Error("Choose a demo payment outcome.");
      return verify({ success: mockSuccess });
    }
    if (mockSuccess !== undefined) throw new Error("Only demo orders accept a simulated payment.");
    if (order.provider === "free") {
      if (order.amountPaise !== 0) throw new Error("A free order must have a zero amount.");
      return verify({});
    }
    if (order.provider !== "razorpay") throw new Error("Unrecognized payment provider.");
    signedProof ??= await collectProof(order, description, buyer);
    const result = await verify(signedProof);
    signedProof = undefined;
    return result;
  }
  return {
    get awaitingVerification() { return Boolean(signedProof); },
    pay(verify, mockSuccess) {
      inFlight ??= settle(verify, mockSuccess).finally(() => { inFlight = undefined; });
      return inFlight;
    },
  };
}
