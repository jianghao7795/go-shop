<script setup lang="ts">
import { ref } from "vue";
import { useRouter } from "vue-router";
import { showToast } from "vant";
import http from "../lib/http";
import { errMsg } from "../lib/errmsg";
import { useUserStore } from "../stores/user";

const router = useRouter();
const user = useUserStore();
const username = ref("");
const code = ref("");
const password = ref("");
const confirmation = ref("");
const saving = ref(false);
const error = ref("");

async function submit() {
  if (saving.value) return;
  error.value = "";
  if (password.value !== confirmation.value) { error.value = "两次输入的密码不一致"; return; }
  saving.value = true;
  try {
    await http.post("/api/password/reset", { username: username.value, code: code.value.trim(), password: password.value });
    code.value = password.value = confirmation.value = "";
    if (user.username === username.value) user.clearSession();
    showToast("密码已重置，请使用新密码登录");
    await router.replace({ name: "login", query: { username: username.value } });
  } catch (err) {
    error.value = errMsg(err, "重置服务暂不可用，请重试");
  } finally { saving.value = false; }
}
</script>

<template>
  <div class="login-page">
    <van-nav-bar title="重置密码" left-arrow @click-left="router.replace('/login')" />
    <div class="login-body">
      <p>请联系商城管理员，核实身份后领取一次性重置码。重置码 15 分钟内有效。</p>
      <van-form @submit="submit">
        <van-cell-group inset>
          <van-field v-model="username" name="username" label="用户名" autocomplete="username" placeholder="请输入注册用户名" :rules="[{ required: true, message: '请输入用户名' }]" />
          <van-field v-model="code" name="code" label="重置码" autocomplete="one-time-code" autocapitalize="none" :spellcheck="false" placeholder="粘贴管理员提供的重置码" :rules="[{ required: true, message: '请输入重置码' }]" />
          <van-field v-model="password" name="password" type="password" autocomplete="new-password" label="新密码" placeholder="6 至 20 个字符" :rules="[{ validator: (v: string) => [...v].length >= 6 && [...v].length <= 20, message: '请输入 6 至 20 个字符' }]" />
          <van-field v-model="confirmation" name="confirmation" type="password" autocomplete="new-password" label="确认密码" placeholder="请再次输入新密码" :rules="[{ required: true, message: '请再次输入新密码' }]" />
        </van-cell-group>
        <p v-if="error" role="alert">{{ error }}</p>
        <div class="login-submit"><van-button round block type="danger" native-type="submit" :loading="saving">重置密码</van-button></div>
      </van-form>
    </div>
  </div>
</template>
