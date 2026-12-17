# syntax=docker/dockerfile:1

# --- Stage 1: Build React + TypeScript + AG Grid static bundle ---
FROM node:22-alpine AS builder
WORKDIR /web

COPY package.json package-lock.json ./
RUN npm ci

COPY . .
RUN npm run build

# --- Stage 2: Unprivileged Nginx serving SPA & proxying /api to go-grid-api ---
FROM nginxinc/nginx-unprivileged:1.27-alpine

COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY --from=builder /web/dist /usr/share/nginx/html

EXPOSE 8080
USER 101
