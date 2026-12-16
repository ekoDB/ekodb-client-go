package ekodb_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"time"

	ekodb "github.com/ekoDB/ekodb-client-go"
)

// Cancel a subscription when its consumer is finished. The local server keeps
// this example runnable without credentials or writes to an ekoDB instance.
func ExampleClient_SubscribeSSE_cancellation() {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: mutation\ndata: {\"collection\":\"orders\",\"event\":\"insert\"}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	client, err := ekodb.NewClientWithConfig(ekodb.ClientConfig{
		BaseURL:     server.URL,
		TokenSource: func() (string, error) { return "example-token", nil },
	})
	if err != nil {
		panic(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sub, err := client.SubscribeSSE(ctx, "orders", nil)
	if err != nil {
		panic(err)
	}
	for event := range sub.Events {
		fmt.Println(event.Event)
		// The consumer is finished. Cancellation also works if Events is full;
		// draining it is optional and is not required to release the connection.
		cancel()
		break
	}
	for streamErr := range sub.Err {
		if !errors.Is(streamErr, context.Canceled) {
			panic(streamErr)
		}
	}
	fmt.Println("subscription canceled")
	// Output:
	// insert
	// subscription canceled
}
