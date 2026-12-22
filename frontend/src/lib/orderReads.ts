import { ref, watch } from "vue";
import http from "./http";
import type { Order, OrderCounts } from "./orders";
import { useUserStore } from "../stores/user";

const revision = ref(0);

export function refreshOrderBadges() {
  revision.value++;
}

export function useUnreadOrderCounts() {
  const user = useUserStore();
  const counts = ref<OrderCounts>();
  watch([() => user.token, revision], async ([token], [previousToken], onCleanup) => {
    if (token !== previousToken) counts.value = undefined;
    if (!token) return;
    const controller = new AbortController();
    onCleanup(() => controller.abort());
    try {
      const { data } = await http.get<OrderCounts>("/api/orders/counts", {
        params: { unread: true }, signal: controller.signal,
        headers: { Authorization: "Bearer " + token },
      });
      if (!controller.signal.aborted && user.token === token) counts.value = data;
    } catch { /* The order list remains available if counters cannot load. */ }
  }, { immediate: true });
  return counts;
}

export async function markOrdersViewed(orders: Order[], token: string) {
  if (!token || !orders.length) return;
  const items = orders.map(({ id, status, aftersaleStatus }) => ({ id, status, aftersaleStatus }));
  try {
    await http.put("/api/orders/read", { items }, { headers: { Authorization: "Bearer " + token } });
    refreshOrderBadges();
  } catch { /* A later successful view retries the acknowledgment. */ }
}
