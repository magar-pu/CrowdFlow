"use client";

import { useCallback, useEffect, useState } from "react";
import { QRCodeSVG } from "qrcode.react";
import {
  AlertTriangle,
  Loader2,
  RefreshCw,
  ShieldCheck,
  WifiOff,
} from "lucide-react";
import { getTicketVaultData } from "@/lib/api/tickets";
import {
  checkAndRunSelfDestruct,
  generateSubtleTOTP,
  getVaultTicket,
  importSecretKey,
  saveVaultTicket,
} from "@/lib/ticketVault";
import type { PurchasedTicket } from "@/types/ticket";

interface DigitalTicketCardProps {
  ticket: PurchasedTicket;
}

const DEFAULT_TOTP_INTERVAL_SECONDS = 30;

function formatTicketDateTime(isoDatetime: string): string {
  if (!isoDatetime) return "TBA";
  const date = new Date(isoDatetime);
  if (isNaN(date.getTime())) return isoDatetime;
  return date.toLocaleString("en-US", {
    weekday: "short",
    month: "short",
    day: "numeric",
    year: "numeric",
    hour: "numeric",
    minute: "2-digit",
    hour12: true,
  });
}

export function DigitalTicketCard({ ticket }: DigitalTicketCardProps) {
  const ticketId = ticket.ticket_id;

  const [cryptoKey, setCryptoKey] = useState<CryptoKey | null>(null);
  const [intervalSeconds, setIntervalSeconds] = useState<number>(
    DEFAULT_TOTP_INTERVAL_SECONDS
  );
  const [totpCode, setTotpCode] = useState<string>("");
  const [secondsRemaining, setSecondsRemaining] = useState<number>(
    DEFAULT_TOTP_INTERVAL_SECONDS
  );
  const [isVaulted, setIsVaulted] = useState<boolean>(false);
  const [isLoadingVault, setIsLoadingVault] = useState<boolean>(true);
  const [vaultError, setVaultError] = useState<string | null>(null);
  const [isExpired, setIsExpired] = useState<boolean>(false);

  // Register Service Worker cleanly
  useEffect(() => {
    if (typeof window !== "undefined" && "serviceWorker" in navigator) {
      navigator.serviceWorker.register("/sw.js").catch((err) => {
        console.warn("SW registration failed:", err);
      });
    }
  }, []);

  const loadAndVaultTicket = useCallback(async () => {
    if (!ticketId) {
      setIsLoadingVault(false);
      setVaultError("Invalid ticket ID.");
      return;
    }

    setIsLoadingVault(true);
    setVaultError(null);
    setTotpCode("");

    try {
      // 1. Check local IndexedDB vault first (instant offline load)
      const vaulted = await getVaultTicket(ticketId);
      if (vaulted) {
        const expired = await checkAndRunSelfDestruct(
          ticketId,
          vaulted.eventEndTime
        );
        if (expired) {
          setIsExpired(true);
          setIsLoadingVault(false);
          return;
        }

        setCryptoKey(vaulted.cryptoKey);
        setIntervalSeconds(
          vaulted.totpIntervalSeconds || DEFAULT_TOTP_INTERVAL_SECONDS
        );
        setIsVaulted(true);
        setIsLoadingVault(false);
        return;
      }

      // 2. Auto-vault silently from authenticated owner-only endpoint
      const res = await getTicketVaultData(ticketId);
      if (!res.success || !res.data?.secretKey) {
        setVaultError(
          res.error?.message ||
            "Unable to load live pass — check your connection and try again."
        );
        setIsLoadingVault(false);
        return;
      }

      const data = res.data;
      const expired = await checkAndRunSelfDestruct(ticketId, data.eventEndTime);
      if (expired) {
        setIsExpired(true);
        setIsLoadingVault(false);
        return;
      }

      const intervalSec =
        data.totpIntervalSeconds && data.totpIntervalSeconds > 0
          ? data.totpIntervalSeconds
          : DEFAULT_TOTP_INTERVAL_SECONDS;

      // Import Base32 secret into non-extractable SubtleCrypto key
      const key = await importSecretKey(data.secretKey);

      // Persist non-extractable CryptoKey only — never plaintext secret
      await saveVaultTicket({
        ticketId: data.ticketId || ticketId,
        orderId: data.orderId || ticket.order_id,
        cryptoKey: key,
        eventEndTime: data.eventEndTime || "",
        eventName: data.eventName || ticket.event_title,
        attendeeName: data.attendeeFullName || "",
        attendeeEmail: data.attendeeEmail || "",
        tierName: data.tierName || ticket.event_category_label,
        seatLabel: data.seatLabel || ticket.seat_number,
        row: data.row || ticket.row,
        seatNumber: data.seatNumber || ticket.seat_number,
        venueName: data.venueName || ticket.venue_name,
        venueCity: data.venueCity || ticket.venue_city,
        eventStart: data.eventStart || ticket.starts_at,
        coverImageUrl: data.coverImageUrl || ticket.cover_image_url,
        ticketStatus: data.ticketStatus || "ready",
        totpIntervalSeconds: intervalSec,
      });

      setCryptoKey(key);
      setIntervalSeconds(intervalSec);
      setIsVaulted(true);
    } catch {
      setVaultError(
        "Unable to load live pass — check your connection and try again."
      );
    } finally {
      setIsLoadingVault(false);
    }
  }, [ticketId, ticket.order_id, ticket.event_title, ticket.event_category_label, ticket.seat_number, ticket.row, ticket.venue_name, ticket.venue_city, ticket.starts_at, ticket.cover_image_url]);

  useEffect(() => {
    loadAndVaultTicket();
  }, [loadAndVaultTicket]);

  // Real rotating TOTP loop (defaults to 30s interval)
  useEffect(() => {
    if (!cryptoKey || isExpired) return;
    let active = true;
    const stepSeconds = intervalSeconds > 0 ? intervalSeconds : DEFAULT_TOTP_INTERVAL_SECONDS;

    async function tick() {
      const nowSec = Math.floor(Date.now() / 1000);
      const rem = stepSeconds - (nowSec % stepSeconds);
      if (active) setSecondsRemaining(rem);

      try {
        const code = await generateSubtleTOTP(cryptoKey!, stepSeconds);
        if (active) setTotpCode(code);
      } catch (err) {
        console.warn("TOTP generation failed:", err);
      }
    }

    tick();
    const timer = setInterval(tick, 1000);
    return () => {
      active = false;
      clearInterval(timer);
    };
  }, [cryptoKey, intervalSeconds, isExpired]);

  if (isExpired) {
    return (
      <div className="relative flex w-full max-w-[420px] flex-col rounded-xl border border-red-200 bg-red-50/50 p-6 text-center shadow-lg select-none">
        <AlertTriangle className="mx-auto mb-3 h-12 w-12 text-red-500" />
        <h3 className="mb-1 text-lg font-bold text-red-700">Ticket Expired</h3>
        <p className="text-xs text-red-600">
          This event has concluded. The ticket pass has been automatically removed from this device&apos;s secure vault.
        </p>
      </div>
    );
  }

  return (
    <div className="relative flex w-full max-w-[420px] flex-col rounded-xl border border-border-subtle bg-surface-white shadow-[0_12px_40px_rgba(15,23,42,0.08)] select-none">
      {/* Cover image with title overlay */}
      <div className="relative h-48 w-full overflow-hidden rounded-t-xl bg-gradient-to-br from-neutral-900 via-neutral-800 to-slate-900">
        {ticket.cover_image_url && (
          // eslint-disable-next-line @next/next/no-img-element
          <img
            src={ticket.cover_image_url}
            alt={ticket.event_title}
            className="h-full w-full object-cover"
          />
        )}
        <div className="absolute inset-0 bg-gradient-to-t from-black/70 via-black/25 to-transparent" />
        <div className="absolute bottom-4 left-6 right-6">
          <span className="mb-2 inline-block rounded bg-surface-white/20 px-2 py-1 font-label-sm text-label-sm uppercase tracking-widest text-surface-white backdrop-blur-md">
            {ticket.event_category_label || "Event Ticket"}
          </span>
          <h2 className="font-headline-sm text-headline-sm font-bold text-surface-white">
            {ticket.event_title}
          </h2>
        </div>
      </div>

      {/* Date / Venue */}
      <div className="p-6 pb-2">
        <div className="mb-4 flex items-start justify-between">
          <div>
            <p className="mb-1 font-body-sm text-body-sm text-text-secondary">
              Date &amp; Time
            </p>
            <p className="font-label-md text-label-md font-semibold text-text-primary">
              {formatTicketDateTime(ticket.starts_at)}
            </p>
          </div>
        </div>
        <div className="mb-2 flex items-start justify-between">
          <div>
            <p className="mb-1 font-body-sm text-body-sm text-text-secondary">
              Venue
            </p>
            <p className="font-label-md text-label-md font-semibold text-text-primary">
              {ticket.venue_name || "TBA"}
            </p>
            {ticket.venue_city && (
              <p className="font-body-sm text-body-sm text-text-secondary">
                {ticket.venue_city}
              </p>
            )}
          </div>
        </div>
      </div>

      {/* Perforated tear line */}
      <div className="relative my-2 flex h-8 w-full items-center justify-between">
        <div className="absolute left-[-16px] z-10 h-8 w-8 rounded-full border-r border-border-subtle bg-background shadow-[inset_-4px_0_6px_rgba(0,0,0,0.02)]" />
        <div className="mx-4 w-full border-t-2 border-dashed border-border-subtle" />
        <div className="absolute right-[-16px] z-10 h-8 w-8 rounded-full border-l border-border-subtle bg-background shadow-[inset_4px_0_6px_rgba(0,0,0,0.02)]" />
      </div>

      {/* Sec / Row / Seat + Rotating Dynamic QR */}
      <div className="flex flex-col items-center p-6 pt-2">
        <div className="mb-5 grid w-full grid-cols-3 gap-4 rounded-lg bg-surface-container-low py-3 text-center">
          <div>
            <p className="mb-1 font-label-sm text-label-sm uppercase tracking-wider text-text-secondary">
              Sec
            </p>
            <p className="font-headline-sm text-headline-sm font-bold text-text-primary">
              {ticket.section || "GA"}
            </p>
          </div>
          <div className="border-x border-border-subtle">
            <p className="mb-1 font-label-sm text-label-sm uppercase tracking-wider text-text-secondary">
              Row
            </p>
            <p className="font-headline-sm text-headline-sm font-bold text-text-primary">
              {ticket.row || "-"}
            </p>
          </div>
          <div>
            <p className="mb-1 font-label-sm text-label-sm uppercase tracking-wider text-text-secondary">
              Seat
            </p>
            <p className="font-headline-sm text-headline-sm font-bold text-text-primary">
              {ticket.seat_number || "GA"}
            </p>
          </div>
        </div>

        {/* Dynamic QR Box */}
        <div className="relative mb-4 flex h-48 w-48 items-center justify-center rounded-xl border-2 border-emerald-500/20 bg-surface-white p-2 shadow-inner">
          {vaultError ? (
            <div className="flex flex-col items-center gap-2 px-3 text-center">
              <WifiOff className="h-7 w-7 text-amber-500" />
              <p className="text-[11px] font-medium leading-snug text-text-secondary">
                {vaultError}
              </p>
              <button
                type="button"
                onClick={loadAndVaultTicket}
                className="mt-1 inline-flex items-center gap-1 rounded-lg bg-primary px-3 py-1.5 text-[11px] font-semibold text-on-primary transition-opacity hover:opacity-90"
              >
                <RefreshCw className="h-3 w-3" />
                Retry
              </button>
            </div>
          ) : isLoadingVault || !totpCode ? (
            <div className="flex h-full w-full flex-col items-center justify-center gap-2 rounded-lg bg-surface-container-low/70">
              <Loader2 className="h-7 w-7 animate-spin text-emerald-600" />
              <span className="text-[11px] font-medium text-text-secondary">
                Loading live pass…
              </span>
            </div>
          ) : (
            <QRCodeSVG
              value={`${ticketId}|${totpCode}`}
              size={176}
              level="M"
              className="h-full w-full"
            />
          )}
        </div>

        <div className="flex w-full flex-col items-center gap-2">
          <p className="max-w-[320px] truncate font-mono text-[10px] uppercase tracking-widest text-text-secondary">
            {ticket.ticket_code || ticketId}
          </p>

          {!vaultError && totpCode && (
            <div className="flex items-center gap-1.5 rounded-full border border-emerald-200 bg-emerald-50 px-3.5 py-1.5 font-mono text-xs font-bold text-emerald-700">
              <RefreshCw className="h-3.5 w-3.5 text-emerald-500" />
              <span>DYNAMIC PASS • Rotates in {secondsRemaining}s</span>
            </div>
          )}
        </div>

        {isVaulted && !vaultError && (
          <div className="mt-4 flex w-full items-center justify-center gap-1.5 border-t border-border-subtle pt-3">
            <span className="inline-flex items-center gap-1.5 rounded-full bg-emerald-50/80 px-3 py-1 text-[11px] font-medium text-emerald-700">
              <ShieldCheck className="h-3.5 w-3.5" />
              Offline Ready — saved securely on this device
            </span>
          </div>
        )}
      </div>

      {/* Inset border highlight */}
      <div className="pointer-events-none absolute left-0 top-0 h-full w-full rounded-xl border border-border-subtle shadow-[inset_0_0_0_1px_rgba(255,255,255,0.5)]" />
    </div>
  );
}
