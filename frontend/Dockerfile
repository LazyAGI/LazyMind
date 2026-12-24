ARG DOCKER_MIRROR=docker.m.daocloud.io/library/
FROM ${DOCKER_MIRROR}node:22-alpine AS builder
WORKDIR /app

ARG ALPINE_MIRROR=https://mirrors.aliyun.com/alpine
ARG NPM_REGISTRY=https://registry.npmmirror.com
ARG VITE_API_BASE_URL
ARG VITE_LAZYMIND_MODE
ARG VITE_HIDE_EVO
ENV NPM_CONFIG_REGISTRY=${NPM_REGISTRY}

RUN sed -i "s|https://dl-cdn.alpinelinux.org/alpine|${ALPINE_MIRROR}|g" /etc/apk/repositories \
    && apk add --no-cache python3 \
    && corepack enable \
    && corepack prepare pnpm@9.15.9 --activate

COPY frontend/package.json frontend/pnpm-lock.yaml frontend/pnpm-workspace.yaml ./
COPY frontend/patches/ ./patches/
RUN pnpm install --frozen-lockfile

COPY desktop/electron/package.json /desktop/electron/
COPY desktop/scripts/resolve-release-version.mjs /desktop/scripts/
COPY frontend/ .
ARG LAZYMIND_IMAGE_TAG=latest
RUN version="$(node scripts/docker-version.mjs)" && \
    VITE_APP_VERSION="$version" NODE_OPTIONS="--max-old-space-size=4096" pnpm build

FROM ${DOCKER_MIRROR}nginx:alpine
WORKDIR /usr/share/nginx/html

COPY --from=builder /app/dist/ /usr/share/nginx/html/
COPY frontend/default.conf.template /etc/nginx/templates/default.conf.template

EXPOSE 80
