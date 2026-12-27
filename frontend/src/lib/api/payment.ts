import { apiRequest } from "@/utils/api";
import { ApiResponse } from "@/types/api";

export interface CreateOrderRequest {
  hold_token: string;
  event_id: number;
  payment_method?: string; // "virtual_account" | "qris" | "credit_card"
  cart_items: {
    cart_item_id: string;
    ticket_category_id: string;
    ticket_category_name: string;
    sale_channel: string;
    unit_face_value: number;
    quantity: number;
    currency: string;
  }[];
}

export interface CreateOrderResponse {
  order_id: string;
  snap_token: string;
  redirect_url?: string;
  gross_amount?: number;
}

export interface OrderTicket {
  id: string;
  orderId: string;
  eventId: number;
  eventName: string;
  ticketTierId: number;
  tierName: string;
  attendeeFullName: string;
  attendeeEmail: string;
  ticketStatus: string;
  seatLabel: string;
  row?: string;
  seatNumber?: string;
  unitPrice: number;
  eventStart?: string;
  eventEnd?: string;
  venueName?: string;
  venueCity?: string;
  coverImageUrl?: string;
}

export interface OrderStatusResponse {
  order_id: string;
  event_id: number;
  event_title: string;
  event_start?: string;
  event_end?: string;
  venue_name?: string;
  venue_city?: string;
  cover_image_url?: string;
  status: "pending" | "paid" | "expired" | "failed" | "refunded" | "refund_pending";
  gross_amount: number;
  net_amount: number;
  quantity: number;
  purchaser_email: string;
  snap_token?: string;
  expires_at?: string;
  paid_at?: string;
  tickets: OrderTicket[];
}

export interface PaymentConfigResponse {
  environment: "sandbox" | "production";
  snap_url: string;
  client_key: string;
}

export async function getPaymentConfig(): Promise<ApiResponse<PaymentConfigResponse>> {
  return apiRequest<PaymentConfigResponse>("/api/v1/payment/config", {
    method: "GET",
  });
}

export async function createOrder(body: CreateOrderRequest): Promise<ApiResponse<CreateOrderResponse>> {
  return apiRequest<CreateOrderResponse>("/api/v1/orders", {
    method: "POST",
    body: JSON.stringify(body),
  });
}

export async function getOrderStatus(orderId: string): Promise<ApiResponse<OrderStatusResponse>> {
  return apiRequest<OrderStatusResponse>(`/api/v1/orders/${encodeURIComponent(orderId)}`, {
    method: "GET",
  });
}
