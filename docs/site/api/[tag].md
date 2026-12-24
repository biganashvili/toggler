---
aside: false
outline: false
---

<script setup>
import { useData } from "vitepress";
const { params } = useData();
</script>

# {{ $params.title }}

<OASpec :key="params.tag" :tags="[params.tag]" hide-info hide-servers hide-branding />
