import { apiRequest } from "@/utils/api";
import { ApiResponse } from "@/types/api";

export interface UserTicket {
  id: string;
  orderId: string;
  eventId: number;
  eventName: string;
  ticketTierId: number;
  tierName: string;
  attendeeFullName: string;
  attendeeEmail: string;
  attendeePhone?: string;
  attendeeNik?: string;
  ticketStatus: string;
  seatLabel: string;
  row?: string;
  seatNumber?: string;
  unitPrice: number;
  /** Event start time, ISO 8601. Absent when the event row is missing. */
  eventStart?: string;
  venueName?: string;
  venueCity?: string;
  coverImageUrl?: string;
  createdAt: string;
  updatedAt: string;
}

export interface TicketQRResponse {
  ticketId: string;
  secureToken: string;
  timeWindow: number;
  refreshInSeconds: number;
  expiredAt: string;
}

export interface MyTicketsListResponse {
  tickets: UserTicket[];
  count: number;
}

/**
 * Fetch all tickets owned by the current authenticated user.
 */
export async function getMyTickets(): Promise<ApiResponse<MyTicketsListResponse>> {
  return apiRequest<MyTicketsListResponse>("/api/v1/my-tickets", {
    method: "GET",
  });
}

/**
 * Fetch active dynamic QR token for a specific ticket.
 */
export async function getTicketQR(ticketId: string): Promise<ApiResponse<TicketQRResponse>> {
  return apiRequest<TicketQRResponse>(`/api/v1/tickets/${encodeURIComponent(ticketId)}/qr`, {
    method: "GET",
  });
}

export interface TicketVaultDataResponse {
  ticketId: string;
  orderId?: string;
  eventId: number;
  eventName: string;
  tierName: string;
  attendeeFullName: string;
  attendeeEmail: string;
  seatLabel: string;
  row?: string;
  seatNumber?: string;
  venueName?: string;
  venueCity?: string;
  eventStart?: string;
  coverImageUrl?: string;
  ticketStatus: string;
  secretKey: string;
  eventEndTime: string;
  totpIntervalSeconds?: number;
}

/**
 * Fetch secret key & metadata to vault ticket offline
 */
export async function getTicketVaultData(ticketId: string): Promise<ApiResponse<TicketVaultDataResponse>> {
  return apiRequest<TicketVaultDataResponse>(`/api/v1/tickets/${encodeURIComponent(ticketId)}/vault`, {
    method: "GET",
  });
}
