<script setup lang="ts">
import { ref } from "vue";
import { useRoute, useRouter } from "vue-router";
import { showToast } from "vant";
import { useUserStore } from "../stores/user";
import { useShopCart } from "../stores/shop";
import http from "../lib/http";
import { httpErrorResponse } from "../lib/errmsg";
import SmsCodeField from "../components/SmsCodeField.vue";

const REMEMBER_KEY = "shop_remember";

const route = useRoute();
const router = useRouter();
const userStore = useUserStore();

const username = ref("");
const password = ref("");
const mode = ref<"password" | "sms">("password");
const mobile = ref("");
const code = ref("");
const requestId = ref("");
const remember = ref(false);
const loading = ref(false);

// 仅记住账号，同时清理旧版本在本机保存的密码。
const saved = localStorage.getItem(REMEMBER_KEY);
if (saved) {
  try {
    const parsed = JSON.parse(saved) as { username?: string; password?: string };
    username.value = parsed.username || "";
    if ("password" in parsed) localStorage.setItem(REMEMBER_KEY, JSON.stringify({ username: username.value }));
    remember.value = true;
  } catch { /* 忽略损坏的缓存 */ }
}
if (route.query.username) username.value = String(route.query.username);

async function onSubmit() {
  if (loading.value) return;
  const sms = mode.value === "sms";
  if (sms && !requestId.value) {
    showToast("请先获取验证码");
    return;
  }
  const identifier = sms ? mobile.value : username.value;
  loading.value = true;
  try {
    const res = sms
      ? await http.post("/api/login/sms/verify", { mobile: identifier, code: code.value, requestId: requestId.value })
      : await http.post("/api/login", { username: identifier, password: password.value });
    if (remember.value) {
      localStorage.setItem(REMEMBER_KEY, JSON.stringify({ username: identifier }));
    } else {
      localStorage.removeItem(REMEMBER_KEY);
    }
    userStore.setAuth(res.data.token, res.data.username || identifier);
    await userStore.validate();
    await useShopCart().mergeFromServer();
    showToast("登录成功");
    router.replace(String(route.query.redirect || "/profile"));
  } catch (err) {
    const response = httpErrorResponse(err);
    showToast(response ? response.message || (sms ? "验证码验证失败" : "账号或密码错误") : "登录服务暂不可用，请稍后重试");
  } finally {
    loading.value = false;
  }
}
</script>

<template>
  <div class="login-page">
    <van-nav-bar title="登录" left-arrow @click-left="$router.back()" />
    <div class="login-body">
      <div class="login-logo">🛍️</div>
      <h2>欢迎登录优选商城</h2>
      <van-tabs v-model:active="mode" :swipeable="false">
        <van-tab title="密码登录" name="password" :disabled="loading" />
        <van-tab title="短信登录" name="sms" :disabled="loading" />
      </van-tabs>
      <van-form @submit="onSubmit">
        <van-cell-group v-if="mode === 'password'" inset>
          <van-field v-model="username" name="username" label="账号" placeholder="用户名 / 手机号" clearable :rules="[{ required: true, message: '请输入用户名或手机号' }]" />
          <van-field v-model="password" type="password" name="password" label="密码" placeholder="请输入密码" clearable :rules="[{ required: true, message: '请输入密码' }]" />
        </van-cell-group>
        <van-cell-group v-else inset>
          <van-field v-model.trim="mobile" name="mobile" label="手机号" type="tel" maxlength="11" autocomplete="tel-national" placeholder="已验证的手机号" :rules="[{ pattern: /^1[3-9][0-9]{9}$/, required: true, message: '请输入正确的 11 位手机号' }]" />
          <SmsCodeField v-model="code" v-model:request-id="requestId" :mobile="mobile" purpose="login" />
        </van-cell-group>
        <div class="login-options">
          <van-checkbox v-model="remember">记住账号</van-checkbox>
          <router-link to="/reset-password" class="login-register">忘记密码？</router-link>
          <router-link to="/register" class="login-register">没有账号？去注册</router-link>
        </div>
        <div class="login-submit">
          <van-button round block type="danger" native-type="submit" :loading="loading">登录</van-button>
        </div>
      </van-form>
      <p v-if="mode === 'sms'" class="login-hint">首次使用请先用密码登录，在「编辑资料」验证手机号。管理员请使用密码登录。</p>
    </div>
  </div>
</template>
