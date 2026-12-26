ARG AGENT_IMAGE=portainer/agent:2.45.6
ARG VECTOR_IMAGE=timberio/vector:0.63.0-alpine
FROM ${AGENT_IMAGE} AS agent
FROM ${VECTOR_IMAGE}
COPY --from=agent /app/ /app/
COPY start-agent.sh /app/start-agent.sh
RUN sed -i 's/\r$//' /app/start-agent.sh && chmod 0755 /app/start-agent.sh
WORKDIR /app
ENV PATH="/app:${PATH}"
ENTRYPOINT ["/bin/sh", "/app/start-agent.sh"]
CMD ["--config", "/config/managed.json", "--threads", "1"]
