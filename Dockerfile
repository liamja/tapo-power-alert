FROM oven/bun:1-alpine

WORKDIR /app

COPY legacy/package.json legacy/server.js ./

EXPOSE 3000

CMD ["bun", "run", "start"]
