/**
 * frontend/src/lib/ticketVault.ts
 *
 * Dynamic Ticket Architecture v2 - Offline PWA + SubtleCrypto TOTP Vault
 * Imports ticket secret into a non-extractable CryptoKey and stores it in IndexedDB.
 * Plaintext secrets are NEVER persisted to IndexedDB.
 */

export interface VaultTicketRecord {
  ticketId: string;
  orderId: string;
  cryptoKey: CryptoKey;
  eventEndTime: string;
  eventName: string;
  attendeeName: string;
  attendeeEmail?: string;
  tierName: string;
  seatLabel: string;
  row?: string;
  seatNumber?: string;
  venueName?: string;
  venueCity?: string;
  eventStart?: string;
  coverImageUrl?: string;
  ticketStatus: string;
  unitPrice?: number;
  totpIntervalSeconds: number;
  savedAt: number;
}

const DB_NAME = "CrowdFlowVaultDB";
const DB_VERSION = 2;
const STORE_NAME = "tickets_vault";
const ORDER_INDEX = "by_order_id";

function openDB(): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    if (typeof window === "undefined" || !window.indexedDB) {
      return reject(new Error("IndexedDB is not supported on this environment"));
    }
    const request = window.indexedDB.open(DB_NAME, DB_VERSION);
    request.onupgradeneeded = (event) => {
      const db = request.result;
      const tx = request.transaction;
      let store: IDBObjectStore;

      if (!db.objectStoreNames.contains(STORE_NAME)) {
        store = db.createObjectStore(STORE_NAME, { keyPath: "ticketId" });
      } else if (tx) {
        store = tx.objectStore(STORE_NAME);
        // Purge legacy v1 records that carried plaintext rawSecretKey
        if (event.oldVersion > 0 && event.oldVersion < 2) {
          store.clear();
        }
      } else {
        return;
      }

      if (!store.indexNames.contains(ORDER_INDEX)) {
        store.createIndex(ORDER_INDEX, "orderId", { unique: false });
      }
    };
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error);
  });
}

export function base32ToBytes(base32: string): Uint8Array {
  const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
  const cleaned = base32.toUpperCase().replace(/[^A-Z2-7]/g, "");
  let bits = 0;
  let value = 0;
  const output = new Uint8Array(Math.floor((cleaned.length * 5) / 8));
  let index = 0;

  for (let i = 0; i < cleaned.length; i++) {
    const charIndex = alphabet.indexOf(cleaned[i]);
    if (charIndex < 0) continue;
    value = (value << 5) | charIndex;
    bits += 5;
    if (bits >= 8) {
      output[index++] = (value >>> (bits - 8)) & 255;
      bits -= 8;
    }
  }
  return output.slice(0, index);
}

/**
 * Import raw Base32 secret into SubtleCrypto non-extractable CryptoKey
 */
export async function importSecretKey(base32Secret: string): Promise<CryptoKey> {
  const keyBytes = base32ToBytes(base32Secret);
  return await window.crypto.subtle.importKey(
    "raw",
    keyBytes.buffer as ArrayBuffer,
    { name: "HMAC", hash: { name: "SHA-1" } },
    false, // extractable = false for security
    ["sign"]
  );
}

/**
 * Generate 6-digit TOTP code using SubtleCrypto HMAC-SHA1
 */
export async function generateSubtleTOTP(
  cryptoKey: CryptoKey,
  intervalSeconds: number = 30
): Promise<string> {
  const safeInterval = intervalSeconds > 0 ? intervalSeconds : 30;
  const currentStep = Math.floor(Date.now() / 1000 / safeInterval);
  const buffer = new ArrayBuffer(8);
  const view = new DataView(buffer);
  view.setBigUint64(0, BigInt(currentStep), false); // Big-endian integer

  const signature = await window.crypto.subtle.sign("HMAC", cryptoKey, buffer);
  const hash = new Uint8Array(signature);

  const offset = hash[hash.length - 1] & 0x0f;
  const binary =
    ((hash[offset] & 0x7f) << 24) |
    ((hash[offset + 1] & 0xff) << 16) |
    ((hash[offset + 2] & 0xff) << 8) |
    (hash[offset + 3] & 0xff);

  const otp = binary % 1000000;
  return otp.toString().padStart(6, "0");
}

/**
 * Save ticket record into IndexedDB (never stores plaintext secret)
 */
export async function saveVaultTicket(
  ticket: Omit<VaultTicketRecord, "savedAt">
): Promise<void> {
  const db = await openDB();
  return new Promise((resolve, reject) => {
    const tx = db.transaction(STORE_NAME, "readwrite");
    const store = tx.objectStore(STORE_NAME);
    const record: VaultTicketRecord = {
      ticketId: ticket.ticketId,
      orderId: ticket.orderId,
      cryptoKey: ticket.cryptoKey,
      eventEndTime: ticket.eventEndTime,
      eventName: ticket.eventName,
      attendeeName: ticket.attendeeName,
      attendeeEmail: ticket.attendeeEmail,
      tierName: ticket.tierName,
      seatLabel: ticket.seatLabel,
      row: ticket.row,
      seatNumber: ticket.seatNumber,
      venueName: ticket.venueName,
      venueCity: ticket.venueCity,
      eventStart: ticket.eventStart,
      coverImageUrl: ticket.coverImageUrl,
      ticketStatus: ticket.ticketStatus,
      unitPrice: ticket.unitPrice,
      totpIntervalSeconds: ticket.totpIntervalSeconds || 30,
      savedAt: Date.now(),
    };
    const req = store.put(record);
    req.onsuccess = () => resolve();
    req.onerror = () => reject(req.error);
  });
}

/**
 * Get ticket record from IndexedDB
 */
export async function getVaultTicket(
  ticketId: string
): Promise<VaultTicketRecord | null> {
  try {
    const db = await openDB();
    return new Promise((resolve, reject) => {
      const tx = db.transaction(STORE_NAME, "readonly");
      const store = tx.objectStore(STORE_NAME);
      const req = store.get(ticketId);
      req.onsuccess = () => {
        const result = req.result as VaultTicketRecord | undefined;
        if (!result || !result.cryptoKey) {
          resolve(null);
          return;
        }
        resolve(result);
      };
      req.onerror = () => reject(req.error);
    });
  } catch {
    return null;
  }
}

/**
 * Get all vaulted ticket records belonging to an order (offline fallback)
 */
export async function getVaultTicketsByOrder(
  orderId: string
): Promise<VaultTicketRecord[]> {
  if (!orderId) return [];
  try {
    const db = await openDB();
    return new Promise((resolve, reject) => {
      const tx = db.transaction(STORE_NAME, "readonly");
      const store = tx.objectStore(STORE_NAME);
      const index = store.index(ORDER_INDEX);
      const req = index.getAll(orderId);
      req.onsuccess = () => {
        const results = (req.result as VaultTicketRecord[] | undefined) ?? [];
        resolve(results.filter((rec) => Boolean(rec && rec.cryptoKey)));
      };
      req.onerror = () => reject(req.error);
    });
  } catch {
    return [];
  }
}

/**
 * Delete ticket record from IndexedDB (Self-Destruct routine)
 */
export async function deleteVaultTicket(ticketId: string): Promise<void> {
  try {
    const db = await openDB();
    return new Promise((resolve, reject) => {
      const tx = db.transaction(STORE_NAME, "readwrite");
      const store = tx.objectStore(STORE_NAME);
      const req = store.delete(ticketId);
      req.onsuccess = () => resolve();
      req.onerror = () => reject(req.error);
    });
  } catch {
    // Ignore error if DB opening fails
  }
}

/**
 * Clear all locally vaulted tickets (called on logout / session invalidation so
 * shared devices never expose a previous account's rotating QR keys).
 */
export async function clearVaultTickets(): Promise<void> {
  try {
    const db = await openDB();
    return new Promise((resolve, reject) => {
      const tx = db.transaction(STORE_NAME, "readwrite");
      const store = tx.objectStore(STORE_NAME);
      const req = store.clear();
      req.onsuccess = () => resolve();
      req.onerror = () => reject(req.error);
    });
  } catch {
    // Ignore error if DB opening fails
  }
}

/**
 * Self-Destruct Routine: check local device time vs Event End Time
 */
export async function checkAndRunSelfDestruct(
  ticketId: string,
  eventEndTimeIso: string
): Promise<boolean> {
  if (!eventEndTimeIso) return false;
  const endTime = new Date(eventEndTimeIso).getTime();
  const now = Date.now();
  if (!isNaN(endTime) && now > endTime) {
    await deleteVaultTicket(ticketId);
    return true;
  }
  return false;
}
