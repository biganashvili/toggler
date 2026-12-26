# Java

The provider plugs into the [OpenFeature Java SDK](https://openfeature.dev/docs/reference/sdks/server/java/). It needs Java 11 or later.

Maven:

```xml
<dependency>
  <groupId>io.github.biganashvili</groupId>
  <artifactId>toggler-java</artifactId>
  <version>0.1.0</version>
</dependency>
<dependency>
  <groupId>dev.openfeature</groupId>
  <artifactId>sdk</artifactId>
  <version>1.23.0</version>
</dependency>
```

Gradle:

```kotlin
implementation("io.github.biganashvili:toggler-java:0.1.0")
implementation("dev.openfeature:sdk:1.23.0")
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
