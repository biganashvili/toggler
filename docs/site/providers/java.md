# Java

::: warning Not on Maven Central yet
For now, build the provider from source and install it in your local Maven repository. To avoid that, use [OFREP](/providers/ofrep).
:::

The provider plugs into the [OpenFeature Java SDK](https://openfeature.dev/docs/reference/sdks/server/java/). It needs Java 11 or later.

```shell
git clone https://github.com/biganashvili/toggler-java
cd toggler-java
./mvnw install
```

Then add it to your project next to `dev.openfeature:sdk`. Use the version in the `pom.xml` you built:

```xml
<dependency>
  <groupId>io.github.biganashvili</groupId>
  <artifactId>toggler-java</artifactId>
  <version><!-- the version you built --></version>
</dependency>
```

## Read a flag

```java
TogglerProvider provider = new TogglerProvider(
    TogglerOptions.builder("http://localhost:8080", System.getenv("TOGGLER_SDK_KEY")).build());

// Doesn't wait: evaluations return defaults until the first flags arrive.
OpenFeatureAPI.getInstance().setProvider(provider);

Client client = OpenFeatureAPI.getInstance().getClient();
boolean enabled = client.getBooleanValue("new-checkout", false);
```

The [toggler-java README](https://github.com/biganashvili/toggler-java) lists every option and has an example app. See also [Outages and events](/providers/behavior).
