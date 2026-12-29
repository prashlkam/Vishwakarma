import { describe, expect, it } from "vitest";
import * as doc from "./doc";
import { mentions, replaceReference } from "./hcl";
import type { Node, Project } from "./types.gen";

const node = (id: string, type: string, name: string, extra: Partial<Node> = {}): Node => ({
  id, type, name, kind: "resource", mode: "form", position: { x: 0, y: 0 }, ...extra,
});

const project = (): Project => ({
  version: doc.emptyProject().version,
  terraform: {},
  nodes: [
    node("a", "aws_vpc", "main", { attributes: { cidr: doc.literal("x") } }),
    node("b", "aws_subnet", "s", {
      attributes: {
        cidr: doc.expression("cidrsubnet(aws_vpc.main.cidr, 8, 1)"),
        ref: { kind: "reference", traversal: ["aws_vpc", "main", "arn"] },
        text: doc.literal("aws_vpc.main"),
      },
      blocks: { timeouts: [{ attributes: { create: doc.expression("aws_vpc.main.t") } }] },
    }),
    node("c", "aws_vpc", "main_2", { mode: "raw", raw: "x = aws_vpc.main.id\n" }),
  ],
  edges: [{ id: "e1", source: "b", target: "a", kind: "attribute", sourceAttr: "vpc_id", targetAttr: "id" }],
  outputs: [{ name: "o", value: { kind: "reference", traversal: ["aws_vpc", "main", "id"] } }],
  variables: [{ name: "v" }],
  locals: [{ name: "l", value: { kind: "variable", name: "v" } }],
});

describe("replaceReference", () => {
  const swap = (s: string) => replaceReference(s, "aws_vpc.main", "aws_vpc.core");
  it("replaces whole names only", () => {
    expect(swap("aws_vpc.main.id")).toBe("aws_vpc.core.id");
    expect(swap("[aws_vpc.main, aws_vpc.main_2, my_aws_vpc.main]")).toBe("[aws_vpc.core, aws_vpc.main_2, my_aws_vpc.main]");
    expect(swap("data.aws_vpc.main.id")).toBe("data.aws_vpc.main.id");
    expect(swap("aws_vpc.main-b.id")).toBe("aws_vpc.main-b.id");
  });
  it("leaves strings alone but not what they interpolate", () => {
    expect(swap('"aws_vpc.main ${aws_vpc.main.id} aws_vpc.main"')).toBe('"aws_vpc.main ${aws_vpc.core.id} aws_vpc.main"');
    expect(swap('"$${aws_vpc.main}"')).toBe('"$${aws_vpc.main}"');
    expect(swap('"a\\"" == aws_vpc.main.id')).toBe('"a\\"" == aws_vpc.core.id');
    expect(swap('"${f({a = "aws_vpc.main"}, aws_vpc.main)}"')).toBe('"${f({a = "aws_vpc.main"}, aws_vpc.core)}"');
  });
  it("leaves comments and heredoc text alone", () => {
    expect(swap("a = 1 # aws_vpc.main\nb = aws_vpc.main")).toBe("a = 1 # aws_vpc.main\nb = aws_vpc.core");
    expect(swap("/* aws_vpc.main */ aws_vpc.main")).toBe("/* aws_vpc.main */ aws_vpc.core");
    expect(swap("<<-EOT\n aws_vpc.main ${aws_vpc.main.id}\n EOT\naws_vpc.main")).toBe(
      "<<-EOT\n aws_vpc.main ${aws_vpc.core.id}\n EOT\naws_vpc.core",
    );
  });
  it("finds mentions by the same rules", () => {
    expect(mentions('"aws_vpc.main"', "aws_vpc.main")).toBe(false);
    expect(mentions('"${aws_vpc.main.id}"', "aws_vpc.main")).toBe(true);
  });
});

describe("renaming", () => {
  it("follows a node everywhere it is referred to", () => {
    const p = doc.renameNode(project(), "a", "core") as Project;
    const [a, b, c] = p.nodes!;
    expect(a!.name).toBe("core");
    expect(b!.attributes!.cidr).toEqual(doc.expression("cidrsubnet(aws_vpc.core.cidr, 8, 1)"));
    expect(doc.valueText(b!.attributes!.ref)).toBe("aws_vpc.core.arn");
    expect(b!.attributes!.text).toEqual(doc.literal("aws_vpc.main"));
    expect(b!.blocks!.timeouts![0]!.attributes!.create).toEqual(doc.expression("aws_vpc.core.t"));
    expect(c!.raw).toBe("x = aws_vpc.core.id\n");
    expect(doc.valueText(p.outputs![0]!.value)).toBe("aws_vpc.core.id");
    expect(p.edges).toEqual(project().edges);
  });
  it("refuses names that are taken or invalid", () => {
    expect(doc.renameNode(project(), "a", "main_2")).toMatch(/already exists/);
    expect(doc.renameNode(project(), "a", "1 x")).toMatch(/letters/);
  });
  it("follows variables", () => {
    const p = doc.renameEntry(project(), "variables", 0, "w") as Project;
    expect(p.variables![0]!.name).toBe("w");
    expect(p.locals![0]!.value).toEqual({ kind: "variable", name: "w" });
  });
});

describe("nodes", () => {
  it("gives new nodes a free name and ID", () => {
    const [p, id] = doc.addNode(project(), { kind: "resource", type: "aws_vpc" }, { x: 1.4, y: 2 });
    expect(doc.nodeById(p, id)).toMatchObject({ name: "main_3", position: { x: 1, y: 2 } });
  });
  it("removes edges with a node and notices what still refers to it", () => {
    const p = doc.removeNodes(project(), ["a"]);
    expect(p.nodes).toHaveLength(2);
    expect(p.edges).toEqual([]);
    expect(doc.isMentioned(p, "aws_vpc.main")).toBe(true);
    expect(doc.isMentioned(p, "aws_vpc.other")).toBe(false);
  });
  it("copies connections along with nodes", () => {
    const [one, [copy]] = doc.duplicateNodes(project(), ["b"]);
    expect(one.edges![1]).toMatchObject({ source: copy, target: "a" });
    const [two, [a, b]] = doc.duplicateNodes(project(), ["a", "b"]);
    expect(two.edges![1]).toMatchObject({ source: b, target: a });
    expect(new Set(two.nodes!.map(doc.address)).size).toBe(5);
  });
});

describe("edges", () => {
  it("takes over from a typed value and is not added twice", () => {
    const e = { source: "a", target: "b", kind: "attribute", sourceAttr: "cidr", targetAttr: "id" } as const;
    const p = doc.addEdge(project(), e);
    expect(p.nodes![0]!.attributes).toBeUndefined();
    expect(doc.addEdge(p, e)).toBe(p);
  });
});

describe("tidy", () => {
  it("puts what is used to the left", () => {
    const p = doc.tidy(project(), [{ source: "c", target: "b" }, { source: "a", target: "c" }]);
    // a, b and c form a cycle here, which must not hang.
    expect(new Set(p.nodes!.map((n) => `${n.position.x},${n.position.y}`)).size).toBe(3);
    const [a, b] = doc.tidy(project(), []).nodes!;
    expect(a!.position.x).toBeLessThan(b!.position.x);
  });
});

describe("small things", () => {
  it("reads references", () => {
    expect(doc.parseReference("aws_vpc.main.id").kind).toBe("reference");
    expect(doc.parseReference("var.x")).toEqual({ kind: "variable", name: "x" });
    expect(doc.parseReference("a.b[0].id")).toEqual(doc.expression("a.b[0].id"));
  });
  it("names files like the generator", () => {
    expect(doc.groupFile({ name: "Core Network" })).toBe("core-network.tf");
    expect(doc.groupFile({ name: "x", file: "y.tf" })).toBe("y.tf");
  });
  it("pins to the major version", () => {
    expect(doc.constraintFor("6.57.1")).toBe("~> 6.0");
    expect(doc.constraintFor("0.9.2")).toBe("~> 0.9.0");
  });
  it("ignores positions when comparing", () => {
    const moved = doc.moveNodes(project(), new Map([["a", { x: 9, y: 9 }]]));
    expect(doc.sameContent(project(), moved)).toBe(true);
    expect(doc.sameContent(project(), doc.removeEdges(project(), ["e1"]))).toBe(false);
  });
});

describe("providers and modules", () => {
  const add = (type: string, provider: string) => {
    const [p, id] = doc.addNode(project(), { kind: "resource", type, provider }, { x: 0, y: 0 });
    return doc.nodeById(p, id)!.meta?.provider;
  };

  it("says which provider a type came from only if the type does not", () => {
    expect(add("google_thing", "google")).toBeUndefined();
    expect(add("google_thing", "google-beta")).toBe("google-beta");
  });

  it("offers aliases and variants of a node's own provider", () => {
    const p: Project = {
      ...project(),
      providers: [{ name: "google" }, { name: "google", alias: "eu" }, { name: "google-beta" }, { name: "aws", alias: "west" }],
    };
    expect(doc.providerChoices(p, node("x", "google_thing", "x"))).toEqual(["google.eu", "google-beta"]);
    expect(doc.providerChoices(p, node("x", "google_thing", "x", { meta: { provider: "google-beta" } }))).toEqual(["google.eu", "google-beta"]);
  });

  it("knows which module sources have versions", () => {
    for (const s of ["terraform-aws-modules/vpc/aws", "a/b/c//modules/d", "app.terraform.io/acme/net/aws"]) expect(doc.isRegistryModule(s)).toBe(true);
    for (const s of ["./modules/net", "../a/b", "github.com/acme/net", "github.com/acme/net/aws", "git::https://x.com/n.git?ref=v1"])
      expect(doc.isRegistryModule(s)).toBe(false);
  });
});
