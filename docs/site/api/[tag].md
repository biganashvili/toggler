---
aside: false
outline: false
---

<script setup>
import { computed } from "vue";
import { useData } from "vitepress";
import spec from "../.vitepress/openapi.json";

const { params } = useData();

// The spec with only this page's operations.
const page = computed(() => {
  const paths = {};
  for (const [path, item] of Object.entries(spec.paths)) {
    const kept = Object.entries(item).filter(([k, v]) => k === "parameters" || v.tags?.includes(params.value.tag));
    if (kept.some(([k]) => k !== "parameters")) paths[path] = Object.fromEntries(kept);
  }
  return { ...spec, paths };
});
</script>

# {{ $params.title }}

<OASpec :key="params.tag" :spec="page" :group-by-tags="false" hide-info hide-servers hide-branding />
