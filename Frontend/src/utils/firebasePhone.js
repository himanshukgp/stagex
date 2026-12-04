import { initializeApp } from "firebase/app";
import {
  initializeAuth,
  inMemoryPersistence,
  RecaptchaVerifier,
  signInWithPhoneNumber,
  signOut,
} from "firebase/auth";

let auth;

export async function sendFirebaseSignupCode(config, phone, container) {
  auth ??= initializeAuth(initializeApp(config), { persistence: inMemoryPersistence });
  const verifier = new RecaptchaVerifier(auth, container, { size: "invisible" });
  try {
    return await signInWithPhoneNumber(auth, "+91" + phone, verifier);
  } finally {
    verifier.clear();
  }
}

export async function confirmFirebaseSignupCode(challenge, code) {
  const { user } = await challenge.confirm(code);
  try {
    return await user.getIdToken();
  } finally {
    await signOut(auth);
  }
}
