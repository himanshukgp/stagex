// Typed API surface. Grouping the endpoints here keeps components free of URL
// strings and makes the backend contract easy to see at a glance. Each function
// maps 1:1 to an operation in Backend/docs/openapi.yaml.
import { request } from "./client";

export const authApi = {
  sendOtp: (phone, purpose) =>
    request("/api/auth/otp/send", { method: "POST", body: { phone, purpose } }),
  verifyOtp: (phone, code, purpose) =>
    request("/api/auth/otp/verify", { method: "POST", body: { phone, code, purpose } }),
  register: (phone, name, password, proof) =>
    request("/api/auth/register", { method: "POST", body: { phone, name, password, ...proof } }),
  login: (phone, { password, otp }) =>
    request("/api/auth/login", { method: "POST", body: { phone, password, otp } }),
};

export const catalogApi = {
  eventTypes: () => request("/api/catalog/event-types"),
  categories: () => request("/api/catalog/categories"),
  ageBands: () => request("/api/catalog/age-bands"),
};

export const eventsApi = {
  list: (filters) => request("/api/events", { query: filters }),
  get: (id) => request(`/api/events/${id}`),
};

export const couponsApi = {
  validate: (code, subtotal, eventId) =>
    request("/api/coupons/validate", { method: "POST", body: { code, subtotal, eventId } }),
};

export const peopleApi = {
  list: () => request("/api/people"),
  create: (person) => request("/api/people", { method: "POST", body: person }),
  update: (id, patch) => request(`/api/people/${id}`, { method: "PATCH", body: patch }),
  remove: (id) => request(`/api/people/${id}`, { method: "DELETE" }),
};

export const registrationsApi = {
  create: (payload) => request("/api/registrations", { method: "POST", body: payload }),
  // The same priced summary as create, persisted nowhere (works while
  // collections are closed).
  quote: (payload) => request("/api/registrations/quote", { method: "POST", body: payload }),
  // Abandon an unpaid draft and release its places (idempotent).
  discard: (id) => request(`/api/registrations/${id}`, { method: "DELETE" }),
  // Cancel a PAID registration (server decides eligibility and the refund owed).
  cancel: (id, reason, note) =>
    request(`/api/registrations/${id}/cancel`, { method: "POST", body: { reason, note } }),
  cancellationReasons: () => request("/api/registrations/cancellation-reasons"),
};

export const paymentsApi = {
  // Public: { collections: "open"|"closed", mode, message }.
  status: () => request("/api/payments/status"),
  createOrder: (registrationId) =>
    request("/api/payments/order", { method: "POST", body: { registrationId } }),
  verify: (registrationId, orderRef, proof) =>
    request("/api/payments/verify", {
      method: "POST", body: { registrationId, razorpayOrderId: orderRef, ...proof },
    }),
  confirm: (registrationId, success) =>
    request("/api/payments/confirm", { method: "POST", body: { registrationId, success } }),
};

export const myApi = {
  events: () => request("/api/my/events"),
  certificates: () => request("/api/my/certificates"),
  notifications: () => request("/api/my/notifications"),
  bookings: () => request("/api/my/bookings"),
  booking: (id) => request(`/api/my/bookings/${id}`),
  cancelBooking: (id, reason, note) =>
    request(`/api/my/bookings/${id}/cancel`, { method: "POST", body: { reason, note } }),
};

// Seat-level ticket booking.
//
// The journey is: seatMap -> hold -> quote -> createBooking -> pay -> confirm.
// A hold is an exclusive claim with a server-set deadline, so every call after
// it can fail with 409 when the window closes — the pages here treat that as a
// normal outcome and send the buyer back to the picker rather than an error page.
export const ticketsApi = {
  seatMap: (eventId) => request(`/api/events/${eventId}/seat-map`),
  hold: (eventId, seatIds) =>
    request("/api/tickets/hold", { method: "POST", body: { eventId, seatIds } }),
  release: (groupId, eventId) =>
    request(`/api/tickets/hold/${groupId}?eventId=${encodeURIComponent(eventId)}`, {
      method: "DELETE",
    }),
  quote: (groupId, coupon = "") =>
    request(`/api/tickets/hold/${groupId}/quote${coupon ? `?coupon=${encodeURIComponent(coupon)}` : ""}`),
  // Prices a selection without holding it (works while collections are closed).
  quoteSeats: (eventId, seatIds, couponCode = "") =>
    request("/api/tickets/quote", { method: "POST", body: { eventId, seatIds, couponCode } }),
  createBooking: (holdGroupId, couponCode = "") =>
    request("/api/tickets/bookings", { method: "POST", body: { holdGroupId, couponCode } }),
  pay: (bookingId) => request(`/api/tickets/bookings/${bookingId}/pay`, { method: "POST" }),
  confirm: (bookingId, providerRef, proof) =>
    request(`/api/tickets/bookings/${bookingId}/confirm`, {
      method: "POST",
      body: { providerRef, ...proof },
    }),
  cancellationReasons: () => request("/api/tickets/cancellation-reasons"),
};

export const feedbackApi = {
  submit: (payload) => request("/api/feedback", { method: "POST", body: payload }),
};
