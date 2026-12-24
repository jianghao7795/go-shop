<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { useRoute, useRouter } from "vue-router";
import { storeToRefs } from "pinia";
import { showToast } from "vant";
import { useShopCart, cartKey, cents, type CartLine } from "../stores/shop";
import CartQuantity from "../components/CartQuantity.vue";
import http from "../lib/http";
import { errMsg } from "../lib/errmsg";

interface Address { id: number; name: string; phone: string; region: string; detail: string; isDefault: boolean; }
interface Coupon { id: number; couponId: number; status: string; title: string; amount: number; minAmount: number; condition: string; startAt: string; endAt: string; }
interface VantCoupon { id: number; value: number; denominations?: number; name: string; condition: string; description: string; startAt: number; endAt: number; unitDesc: string; reason?: string; }

function toVantCoupon(c: Coupon): VantCoupon {
  return {
    id: c.id,
    value: cents(c.amount),
    denominations: cents(c.amount),
    name: c.title,
    condition: c.condition,
    description: "",
    startAt: Math.floor(new Date(c.startAt).getTime() / 1000),
    endAt: Math.floor(new Date(c.endAt).getTime() / 1000),
    unitDesc: "元",
  };
}

const route = useRoute();
const router = useRouter();
const shopCart = useShopCart();
const { locked, submitting, syncError, pendingCheckout } = storeToRefs(shopCart);
const directItem = ref<CartLine | null>(null);
const previewError = ref("");
const previewLoading = ref(false);
const direct = computed(() => pendingCheckout.value ? !!pendingCheckout.value.direct : route.query.product !== undefined);
const checkedItems = computed(() => direct.value ? (directItem.value ? [directItem.value] : []) : shopCart.checkedItems);
const orderLines = computed(() => {
  const pending = pendingCheckout.value;
  if (pending) return pending.items.map((item, i) => {
    const label = pending.labels?.[i];
    return { ...item, name: label?.name || '商品 #' + item.productId, specs: label?.specs || (item.skuId ? '规格 #' + item.skuId : ''),
      emoji: label?.emoji || '', color: label?.color || '', priceChanged: false, editable: undefined };
  });
  return checkedItems.value.map(line => ({ productId: line.product.id, skuId: line.skuId, name: line.product.name,
    price: line.product.price, quantity: line.quantity, specs: line.specs, emoji: line.product.emoji, color: line.product.color,
    priceChanged: line.priceChanged, editable: direct.value ? undefined : line }));
});
const subtotalCents = computed(() => orderLines.value.reduce((sum, item) => sum + cents(item.price) * item.quantity, 0));

async function refreshItems() {
  if (pendingCheckout.value) return true;
  if (!direct.value) return shopCart.refresh();
  previewLoading.value = true;
  previewError.value = "";
  try {
    directItem.value = await shopCart.previewPurchase(Number(route.query.product), Number(route.query.sku ?? 0), Number(route.query.quantity));
    return true;
  } catch (error) {
    directItem.value = null;
    previewError.value = errMsg(error, error instanceof Error ? error.message : "商品信息加载失败");
    return false;
  } finally { previewLoading.value = false; }
}

const addresses = ref<Address[]>([]);
const addressState = ref<'loading' | 'ready' | 'error'>('loading');
const selectedAddressId = ref<number | null>(null);
const coupons = ref<Coupon[]>([]);
const showCouponPopup = ref(false);
const chosenCouponId = ref<number | null>(null);

const usable = (c: Coupon) => subtotalCents.value >= cents(c.minAmount) && Date.now() >= Date.parse(c.startAt) && Date.now() <= Date.parse(c.endAt);
const availableCoupons = computed(() => coupons.value.filter(usable).map(toVantCoupon));
const disabledCoupons = computed(() => coupons.value.filter(c => !usable(c)).map(c => ({ ...toVantCoupon(c), reason: subtotalCents.value < cents(c.minAmount) ? "未达使用门槛" : "不在有效期" })));
const chosenCoupon = computed(() => availableCoupons.value.findIndex(c => c.id === chosenCouponId.value));

const selectedAddress = computed(() => addresses.value.find(a => a.id === selectedAddressId.value) ?? null);
const missingSelection = computed(() => addressState.value === 'ready' && selectedAddressId.value !== null && !selectedAddress.value);

const selectedCoupon = computed(() => chosenCoupon.value >= 0 ? availableCoupons.value[chosenCoupon.value] || null : null);

const discountCents = computed(() => pendingCheckout.value
  ? subtotalCents.value - cents(pendingCheckout.value.expectedAmount)
  : Math.min(selectedCoupon.value?.value ?? 0, subtotalCents.value));
const payAmount = computed(() => pendingCheckout.value?.expectedAmount ?? (subtotalCents.value - discountCents.value) / 100);

async function loadAddresses() {
  addressState.value = 'loading';
  try {
    const res = await http.get<Address[]>('/api/addresses');
    addresses.value = res.data;
    const saved = Number(localStorage.getItem(shopCart.addressStorageKey));
    const first = res.data.find(a => a.isDefault) ?? res.data[0];
    selectedAddressId.value = saved || selectedAddressId.value || first?.id || null;
    if (!saved && selectedAddressId.value) localStorage.setItem(shopCart.addressStorageKey, String(selectedAddressId.value));
    addressState.value = 'ready';
  } catch { addressState.value = 'error'; showToast('收货地址加载失败，请重试'); }
}

async function loadCoupons() {
  try {
    const res = await http.get("/api/coupons/mine");
    coupons.value = res.data.filter((c: Coupon) => c.status === "unused");
  } catch { showToast("优惠券加载失败，请重试"); }
}

function onCouponChange(index: number) {
  if (locked.value) return;
  chosenCouponId.value = availableCoupons.value[index]?.id ?? null;
  showCouponPopup.value = false;
}

async function submitOrder() {
  if (submitting.value || shopCart.loading || previewLoading.value) return;
  const addr = selectedAddress.value;
  if (!pendingCheckout.value && !checkedItems.value.length) { showToast("请选择要结算的商品"); return; }
  if (!pendingCheckout.value && addressState.value !== 'ready') {
    if (addressState.value === 'error') await loadAddresses();
    return;
  }
  if (!pendingCheckout.value && !addr) {
    showToast(missingSelection.value ? '原收货地址已失效，请重新选择' : '请先添加收货地址');
    router.push(addresses.value.length ? '/address?select=1' : '/address/edit');
    return;
  }
  try {
    if (!pendingCheckout.value) {
      const signature = () => JSON.stringify(checkedItems.value.map(it => [it.product.id, it.skuId, it.quantity, it.product.price]));
      const before = signature();
      if (!await refreshItems()) { showToast(previewError.value || shopCart.syncError || "商品信息刷新失败"); return; }
      if (signature() !== before) { showToast("商品价格、库存或数量已更新，请确认后重新提交"); return; }
    }
    const order = await shopCart.checkout(addr?.id ?? 0, selectedCoupon.value?.id ?? 0, payAmount.value, direct.value ? directItem.value ?? undefined : undefined);
    localStorage.removeItem(shopCart.addressStorageKey);
    selectedAddressId.value = null;
    showToast("下单成功");
    router.replace("/orders/" + order.id);
  } catch (err) {
    const fallback = err instanceof Error && err.message ? err.message : "下单失败";
    showToast(pendingCheckout.value ? "订单结果待确认，请点击重试确认订单" : errMsg(err, fallback));
    if (!pendingCheckout.value) { void refreshItems(); void loadCoupons(); void loadAddresses(); }
  }
}

onMounted(() => {
  if (pendingCheckout.value) return;
  loadAddresses();
  loadCoupons();
  void refreshItems();
});
</script>

<template>
  <div class="sub-page">
    <van-nav-bar title="确认订单" left-arrow @click-left="$router.back()" />
    <van-notice-bar v-if="pendingCheckout" text="上次订单结果待确认，重试将继续确认同一笔订单" />
    <van-notice-bar v-else-if="syncError" :text="syncError" right-icon="replay" @click="shopCart.refresh" />
    <van-loading v-if="previewLoading && !checkedItems.length && !pendingCheckout" />
    <van-empty v-else-if="previewError && !pendingCheckout" :description="previewError"><van-button @click="refreshItems">重新加载</van-button></van-empty>
    <van-empty v-else-if="!checkedItems.length && !pendingCheckout" description="请选择要结算的商品" />
    <template v-else>
      <van-cell-group inset class="checkout-address">
        <van-cell :is-link="!locked" @click="!locked && router.push('/address?select=1')">
          <template #title>
            <div v-if="pendingCheckout">使用提交订单时确认的收货地址</div>
            <div v-else-if="selectedAddress">
              <div class="address-title"><strong>{{ selectedAddress.name }}</strong><span>{{ selectedAddress.phone }}</span></div>
              <div class="address-detail">{{ selectedAddress.region }} {{ selectedAddress.detail }}</div>
            </div>
            <div v-else class="checkout-no-addr">{{ missingSelection ? '原收货地址已失效，请重新选择' : '请选择收货地址' }}</div>
          </template>
        </van-cell>
      </van-cell-group>
      <van-cell-group inset class="checkout-coupon">
        <van-cell v-if="pendingCheckout" title="优惠券" :value="pendingCheckout.userCouponId ? '已选优惠券' : '未使用'" />
        <van-coupon-cell v-else title="优惠券" :coupons="availableCoupons" :chosen-coupon="chosenCoupon" @click="!locked && (showCouponPopup = true)" />
      </van-cell-group>
      <van-cell-group inset class="checkout-items">
        <van-cell v-for="item in orderLines" :key="cartKey(item.productId, item.skuId)" :title="item.name">
          <template #icon><div class="cart-thumb" :style="{ background: item.color }">{{ item.emoji }}</div></template>
          <template #label>{{ item.specs || ('单价 ¥' + item.price.toFixed(2)) }}{{ item.priceChanged ? ' · 价格已更新' : '' }}</template>
          <template #value>
            <div class="checkout-line">
              <span>¥{{ (cents(item.price) * item.quantity / 100).toFixed(2) }}</span>
              <CartQuantity v-if="item.editable" :item="item.editable" />
              <span v-else>×{{ item.quantity }}</span>
            </div>
          </template>
        </van-cell>
      </van-cell-group>
      <div class="checkout-total">
        <div class="checkout-total-row"><span>商品合计</span><span>¥{{ (subtotalCents / 100).toFixed(2) }}</span></div>
        <div v-if="discountCents > 0" class="checkout-total-row"><span>优惠</span><span class="checkout-discount">-¥{{ (discountCents / 100).toFixed(2) }}</span></div>
        <div class="checkout-total-row"><span>实付</span><b>¥{{ payAmount.toFixed(2) }}</b></div>
      </div>
      <div class="checkout-submit">
        <van-button block round type="danger" :loading="submitting || shopCart.loading || previewLoading" @click="submitOrder">{{ pendingCheckout ? '重试确认订单' : '提交订单' }}</van-button>
      </div>
    </template>
    <van-popup v-model:show="showCouponPopup" position="bottom" round>
      <div class="coupon-list-popup">
        <van-coupon-list
          :coupons="availableCoupons"
          :disabled-coupons="disabledCoupons"
          :chosen-coupon="chosenCoupon"
          :show-exchange-bar="false"
          close-button-text="不使用优惠券"
          @change="onCouponChange"
        />
      </div>
    </van-popup>
  </div>
</template>
