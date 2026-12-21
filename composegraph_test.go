package composegraph_test

import (
	"os"
	"path/filepath"
	"testing"

	. "github.com/smartystreets/goconvey/convey"

	"github.com/zkrebbekx/composegraph"
)

func TestToMermaidBasics(t *testing.T) {
	Convey("Given a compose file with two services and no depends_on", t, func() {
		src := []byte(`
services:
  api:
    image: api
  db:
    image: db
`)
		Convey("When converted to Mermaid", func() {
			mmd, err := composegraph.ToMermaid(src)

			Convey("Then both services appear as plain rectangle nodes, ungrouped", func() {
				So(err, ShouldBeNil)
				So(mmd, ShouldContainSubstring, "n1[api]")
				So(mmd, ShouldContainSubstring, "n2[db]")
				So(mmd, ShouldNotContainSubstring, "subgraph")
			})
		})
	})

	Convey("Given a service depending on another with the default condition", t, func() {
		src := []byte(`
services:
  api:
    image: api
    depends_on:
      - db
  db:
    image: db
`)
		Convey("When converted to Mermaid", func() {
			mmd, err := composegraph.ToMermaid(src)

			Convey("Then it is a plain unlabeled edge", func() {
				So(err, ShouldBeNil)
				So(mmd, ShouldContainSubstring, "n1 --> n2\n")
			})
		})
	})

	Convey("Given a service depending on another with a non-default condition", t, func() {
		src := []byte(`
services:
  api:
    image: api
    depends_on:
      db:
        condition: service_healthy
  db:
    image: db
`)
		Convey("When converted to Mermaid", func() {
			mmd, err := composegraph.ToMermaid(src)

			Convey("Then the edge is labeled with the condition, service_ prefix stripped", func() {
				So(err, ShouldBeNil)
				So(mmd, ShouldContainSubstring, "n1 -->|healthy| n2")
			})
		})
	})

	Convey("Given services sharing a network", t, func() {
		src := []byte(`
services:
  api:
    image: api
    networks: [back]
  db:
    image: db
    networks: [back]
`)
		Convey("When converted to Mermaid", func() {
			mmd, err := composegraph.ToMermaid(src)

			Convey("Then both are clustered in a subgraph titled after the network", func() {
				So(err, ShouldBeNil)
				So(mmd, ShouldContainSubstring, "subgraph net_back [back]")
				So(mmd, ShouldContainSubstring, "end")
			})
		})
	})

	Convey("Given a service with a healthcheck", t, func() {
		src := []byte(`
services:
  db:
    image: db
    healthcheck:
      test: ["CMD", "pg_isready"]
`)
		Convey("When converted to Mermaid", func() {
			mmd, err := composegraph.ToMermaid(src)

			Convey("Then it renders as a stadium-shaped node", func() {
				So(err, ShouldBeNil)
				So(mmd, ShouldContainSubstring, "n1([db])")
			})
		})
	})

	Convey("Given a service using volumes_from", t, func() {
		src := []byte(`
services:
  app:
    image: app
    volumes_from:
      - data
  data:
    image: data
`)
		Convey("When converted to Mermaid", func() {
			mmd, err := composegraph.ToMermaid(src)

			Convey("Then the edge is labeled volumes", func() {
				So(err, ShouldBeNil)
				So(mmd, ShouldContainSubstring, "n1 -->|volumes| n2")
			})
		})
	})

	Convey("Given a service name containing characters unsafe for a bare Mermaid ID", t, func() {
		src := []byte(`
services:
  fake-gcs.server:
    image: x
`)
		Convey("When converted to Mermaid", func() {
			mmd, err := composegraph.ToMermaid(src)

			Convey("Then the name is kept verbatim as the label, addressed by a generated ID", func() {
				So(err, ShouldBeNil)
				So(mmd, ShouldContainSubstring, "n1[fake-gcs.server]")
			})
		})
	})

	Convey("Given malformed YAML", t, func() {
		src := []byte("services: [this is not a map")

		Convey("When converted to Mermaid", func() {
			_, err := composegraph.ToMermaid(src)

			Convey("Then it returns an error", func() {
				So(err, ShouldNotBeNil)
			})
		})
	})
}

func TestToMermaidMerged(t *testing.T) {
	Convey("Given a base compose file and an override adding a healthcheck and a new service", t, func() {
		base := []byte(`
services:
  api:
    image: api
    depends_on: [db]
  db:
    image: db
`)
		override := []byte(`
services:
  api:
    healthcheck:
      test: ["CMD", "true"]
  cache:
    image: redis
`)
		Convey("When merged and converted to Mermaid", func() {
			mmd, err := composegraph.ToMermaidMerged([][]byte{base, override})

			Convey("Then the override's healthcheck and new service are folded in, depends_on is kept", func() {
				So(err, ShouldBeNil)
				So(mmd, ShouldContainSubstring, "([api])") // healthcheck from override -> stadium
				So(mmd, ShouldContainSubstring, "[cache]")
				So(mmd, ShouldContainSubstring, "[db]")
				So(mmd, ShouldContainSubstring, "--> n3\n") // api -> db preserved (db sorts 3rd: api, cache, db)
			})
		})
	})

	Convey("Given an override that adds a network to an existing service", t, func() {
		base := []byte(`
services:
  api:
    image: api
    networks: [front]
`)
		override := []byte(`
services:
  api:
    networks: [back]
`)
		Convey("When merged", func() {
			mmd, err := composegraph.ToMermaidMerged([][]byte{base, override})

			Convey("Then both networks are present (union, not replace)", func() {
				So(err, ShouldBeNil)
				So(mmd, ShouldContainSubstring, "subgraph net_back [back]")
			})
		})
	})
}

func TestRenderMergedProducesSVG(t *testing.T) {
	Convey("Given two compose files to merge", t, func() {
		base := []byte("services:\n  api:\n    image: api\n")
		override := []byte("services:\n  db:\n    image: db\n")

		Convey("When rendered", func() {
			svg, err := composegraph.RenderMerged([][]byte{base, override})

			Convey("Then it produces valid SVG output", func() {
				So(err, ShouldBeNil)
				So(string(svg), ShouldContainSubstring, "<svg")
			})
		})
	})
}

func TestParseGraph(t *testing.T) {
	Convey("Given a compose file with two services and one edge", t, func() {
		src := []byte("services:\n  api:\n    image: api\n    depends_on: [db]\n  db:\n    image: db\n")

		Convey("When parsed", func() {
			g, format, err := composegraph.ParseGraph(src)

			Convey("Then it reports the format and the structured graph", func() {
				So(err, ShouldBeNil)
				So(format, ShouldEqual, "compose")
				So(len(g.Nodes), ShouldEqual, 2)
				So(len(g.Edges), ShouldEqual, 1)
			})
		})
	})

	Convey("Given a Kubernetes Service manifest", t, func() {
		src := []byte("apiVersion: v1\nkind: Service\nmetadata:\n  name: api\nspec:\n  selector: {app: api}\n")

		Convey("When parsed", func() {
			_, format, err := composegraph.ParseGraph(src)

			Convey("Then it reports the k8s format", func() {
				So(err, ShouldBeNil)
				So(format, ShouldEqual, "k8s")
			})
		})
	})
}

func TestRenderProducesSVG(t *testing.T) {
	Convey("Given a simple compose file", t, func() {
		src := []byte(`
services:
  api:
    image: api
    depends_on: [db]
  db:
    image: db
`)
		Convey("When rendered", func() {
			svg, err := composegraph.Render(src)

			Convey("Then it produces valid SVG output", func() {
				So(err, ShouldBeNil)
				So(string(svg), ShouldContainSubstring, "<svg")
			})
		})
	})
}

// Real-world fixtures, copied into testdata/ from the user's own repos —
// the diagram doesn't need to be pixel-perfect, but composegraph must not
// choke on what people actually write.
func realFixtures() []struct {
	file     string
	services []string
} {
	return []struct {
		file     string
		services []string
	}{
		{"godump.yml", []string{"clickhouse", "fake-gcs-server", "godump"}},
		{"go-coffeeshop.yml", []string{"postgres", "rabbitmq", "proxy", "product", "counter", "barista", "kitchen", "web"}},
		{"monolith-microservice-shop.yml", nil},
		{"cosmo.yml", nil},
		{"opentelemetry-demo.yml", nil},
	}
}

func TestRealFixtures(t *testing.T) {
	for _, fx := range realFixtures() {
		Convey("Given the real-world compose file "+fx.file, t, func() {
			src, err := os.ReadFile(filepath.Join("testdata", fx.file))
			So(err, ShouldBeNil)

			Convey("When rendered to SVG", func() {
				svg, err := composegraph.Render(src)

				Convey("Then it renders without error", func() {
					So(err, ShouldBeNil)
					So(string(svg), ShouldContainSubstring, "<svg")
				})
			})

			Convey("When converted to Mermaid", func() {
				mmd, err := composegraph.ToMermaid(src)

				Convey("Then every known service appears as a node", func() {
					So(err, ShouldBeNil)
					for _, svc := range fx.services {
						So(mmd, ShouldContainSubstring, svc)
					}
				})
			})
		})
	}
}
