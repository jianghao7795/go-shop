<script setup lang="ts">
import { ref, watch } from "vue";
import { useRouter } from "vue-router";
import { showToast, showImagePreview } from "vant";
import { useUserStore } from "../stores/user";
import { useNotificationStore } from "../stores/notification";
import { avatarSrc } from "../lib/avatar";
import { fetchOrderCounts, type OrderCounts } from "../lib/orders";

const router = useRouter();
const userStore = useUserStore();
const notificationStore = useNotificationStore();
const orderCounts = ref<OrderCounts>();
const orderShortcuts = [
  { status: "pending", icon: "pending-payment", text: "待付款" },
  { status: "shipped", icon: "logistics", text: "待收货" },
  { status: "completed", icon: "comment-o", text: "待评价" },
  { status: "aftersale", icon: "after-sale", text: "售后" },
];

watch(() => userStore.token, async (token, _, onCleanup) => {
  orderCounts.value = undefined;
  if (!token) return;

  const controller = new AbortController();
  onCleanup(() => controller.abort());
  try {
    orderCounts.value = await fetchOrderCounts(controller.signal);
  } catch {
    // An unavailable count does not prevent opening the orders page.
  }
}, { immediate: true });

function goLogin() {
  router.push({ name: "login", query: { redirect: "/profile" } });
}

async function logout() {
  if (!userStore.isLoggedIn) return;
  const recorded = await userStore.logout();
  if (!userStore.isLoggedIn) showToast(recorded ? "已退出登录" : "已退出此设备，服务器尚未确认登录凭证失效");
}

function goOrders(status = "") {
  router.push({ name: "orders", query: status ? { status } : {} });
}

function previewAvatar() {
  const src = avatarSrc(userStore.avatar);
  if (src) showImagePreview({ images: [src], closeable: true, closeOnClickImage: true });
}
</script>

<template>
  <div class="sub-page profile-page">
    <van-nav-bar title="个人中心" />
    <section class="profile-header">
      <div class="avatar" @click="previewAvatar">
        <img v-if="avatarSrc(userStore.avatar)" :src="avatarSrc(userStore.avatar)" alt="头像" />
        <span v-else>{{ userStore.avatar || "👤" }}</span>
      </div>
      <div>
        <h2>{{ userStore.isLoggedIn ? userStore.displayName : "优选用户" }}</h2>
        <p>
          {{ userStore.isLoggedIn ? "欢迎回来" : "登录后享受更多会员权益" }}
        </p>
      </div>
      <van-button v-if="!userStore.isLoggedIn" round plain type="danger" size="small" @click="goLogin">立即登录</van-button>
      <van-button v-else round plain size="small" @click="logout">退出登录</van-button>
    </section>
    <van-cell-group inset>
      <van-cell title="我的订单" value-class="all-orders-link" center is-link @click="goOrders()">
        <template #value>
          <span>查看全部</span>
          <van-badge v-if="orderCounts && orderCounts.total > 0" class="all-orders-count" :content="orderCounts.total" />
        </template>
      </van-cell>
      <van-grid :column-num="orderShortcuts.length" :border="false">
        <van-grid-item
          v-for="shortcut in orderShortcuts"
          :key="shortcut.status"
          :icon="shortcut.icon"
          :text="shortcut.text"
          :badge="orderCounts?.byStatus[shortcut.status] || undefined"
          @click="goOrders(shortcut.status)"
        />
      </van-grid>
    </van-cell-group>
    <van-cell-group inset class="profile-tools">
      <van-cell title="编辑资料" icon="edit" is-link @click="router.push('/profile/edit')" />
      <van-cell v-if="userStore.isAdmin" title="管理后台" icon="manager-o" is-link @click="router.push('/admin')" />
      <van-cell title="优惠券" icon="coupon-o" is-link @click="router.push('/coupons')" />
      <van-cell title="收货地址" icon="location-o" is-link @click="router.push('/address')" />
      <van-cell title="消息通知" icon="bell" is-link @click="router.push('/notifications')">
        <template #value>
          <van-badge v-if="notificationStore.unread > 0" :content="notificationStore.unread" style="margin-top: 13px; margin-right: 15px" />
        </template>
      </van-cell>
      <van-cell title="客服与帮助" icon="service-o" is-link @click="router.push('/service')" />
    </van-cell-group>
  </div>
</template>

<style scoped>
:deep(.all-orders-link) {
  display: flex;
  flex: none;
  align-items: center;
  gap: 6px;
  white-space: nowrap;
}
.all-orders-count {
  transform: none;
}
.profile-header .avatar img {
  width: 100%;
  height: 100%;
  border-radius: 50%;
  object-fit: cover;
}
</style>
