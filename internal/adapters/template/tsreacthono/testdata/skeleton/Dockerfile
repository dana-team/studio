# Built by RCS Studio's image builder (image-builder-operator). Studio writes
# the defaults of BASE_IMAGE (the mirrored Node 24 image) and NPM_REGISTRY
# (the npm mirror) when it creates the app, from template.options.baseImage
# and .npmRegistry; neither has a public default.
ARG BASE_IMAGE

FROM ${BASE_IMAGE} AS build
ARG NPM_REGISTRY
WORKDIR /app
COPY package.json package-lock.json ./
RUN if [ -n "$NPM_REGISTRY" ]; then npm config set registry "$NPM_REGISTRY"; fi && npm ci
COPY . .
RUN npm run build && npm prune --omit=dev

FROM ${BASE_IMAGE}
WORKDIR /app
ENV NODE_ENV=production PORT=8080
COPY --from=build /app/package.json /app/rcs-app.yaml ./
COPY --from=build /app/node_modules ./node_modules
COPY --from=build /app/dist ./dist
USER node
EXPOSE 8080
CMD ["node", "dist/server.js"]
