FROM scratch
ARG TARGETARCH
LABEL org.opencontainers.image.source="https://github.com/gxbrave/Auto-CFDNS"
COPY dist/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY dist/${TARGETARCH}/ /opt/autocfdns/
COPY --chown=10001:10001 dist/data/ /data/
VOLUME ["/data"]
USER 10001:10001
ENV ACF_INITIAL_LISTEN=0.0.0.0:8080
EXPOSE 8080
ENTRYPOINT ["/opt/autocfdns/autocfdns","-data","/data"]
