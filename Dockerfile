FROM hashicorp/vault:2.2.3@sha256:df86384e9c87a4b5fdabfd7440a2f00ca5689cbc78742278d53900dec781bf0f AS vault
FROM postgres:17-alpine@sha256:84962f84a57fd2e6333de040999ad81cb6497e10bbf428579955fec06c5db325 AS controller
RUN apk upgrade --no-cache && rm -f /usr/local/bin/gosu
COPY --chmod=0555 --from=vault /bin/vault /usr/local/bin/vault
COPY --chmod=0555 .build/controller /usr/local/bin/controller
USER 70:70
ENTRYPOINT ["/usr/local/bin/controller"]

FROM eclipse-temurin:21-jre-alpine@sha256:5d7689f47d670aca766b9503a70bccc2d73b4eb9221ae8f714ae958313c4ce70 AS service
RUN apk upgrade --no-cache
COPY --chmod=0555 .build/classes /app
COPY --chmod=0555 .build/lib /lib/java
USER 10001:10001
ENTRYPOINT ["java","-Xmx96m","-cp","/app:/lib/java/*","drill.Service"]
