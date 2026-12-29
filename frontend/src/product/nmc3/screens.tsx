"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { FormEvent, useState } from "react";
import Logo from "@/components/brand/Logo";
import { writeToken } from "@/product/api";
import { supabase } from "@/product/supabase";
import { nmc } from "./client";
import signIn from "./signin.module.css";

export function SignInScreen() {
  const router = useRouter();
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");

  async function onSubmit(event: FormEvent) {
    event.preventDefault();
    setError("");
    // Without Supabase, sign in with the seeded local employees. The API refuses this in production.
    if (!supabase || process.env.NEXT_PUBLIC_LOCAL_AUTH === "true") {
      try {
        const session = await nmc<{ access_token: string }>("/api/v1/auth/local-session", { method: "POST", body: JSON.stringify({ email, password }) });
        writeToken(session.access_token);
      } catch (err) { setError(err instanceof Error ? err.message : "Sign-in failed"); return; }
    } else {
      const { error: signInError } = await supabase.auth.signInWithPassword({ email, password });
      if (signInError) {
        // Supabase rejects some seeded addresses, including ali-analytics@nmc2.test.
        // The local employee password still signs those people in.
        const local = await fetch("/api/v1/auth/local-session", {
          method: "POST",
          headers: { "Content-Type": "application/json", Accept: "application/json" },
          body: JSON.stringify({ email, password }),
        });
        const body = local.ok ? ((await local.json()) as { access_token?: string }) : null;
        if (!body?.access_token) {
          setError(signInError.message);
          return;
        }
        writeToken(body.access_token);
      }
    }
    const next = new URLSearchParams(window.location.search).get("next");
    router.push(next && next.startsWith("/") && !next.startsWith("//") && !next.includes("\\") ? next : "/dashboard");
  }

  return (
    <form onSubmit={onSubmit} className={signIn.page}>
      <div className={signIn.card}>
        <Logo className={signIn.logo} />
        <div>
          <h1>Sign in</h1>
          <p className="muted">NMC2 employees use the account issued for their team.</p>
        </div>
        <input className="input" placeholder="Email" value={email} onChange={(event) => setEmail(event.target.value)} data-testid="email" autoComplete="username" />
        <input className="input" placeholder="Password" type="password" value={password} onChange={(event) => setPassword(event.target.value)} data-testid="password" autoComplete="current-password" />
        {error ? <p className={signIn.error}>{error}</p> : null}
        <button className="btn solid" type="submit">Sign in</button>
      </div>
    </form>
  );
}

export function CallbackScreen() {
  return (
    <div className={signIn.page}>
      <div className={signIn.card}>
        <Logo className={signIn.logo} />
        <div>
          <h1>Email confirmed</h1>
          <p className="muted">You can sign in now.</p>
        </div>
        <Link className="btn solid" href="/sign-in">Go to sign-in</Link>
      </div>
    </div>
  );
}
