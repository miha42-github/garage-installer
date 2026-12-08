#!/usr/bin/env -S deno run --allow-all
/**
 * Garage Cluster Installer (DEPRECATED: use garage-tui, in garage-tui/)
 * 
 * Interactive wizard for deploying a two-node Garage S3-compatible
 * object storage cluster using Docker. Kept, fixes only, for the clusters
 * it has installed until garage-tui can take them over.
 * 
 * Usage: 
 *   ./garage-installer          # Install Garage cluster
 *   ./garage-installer uninstall  # Uninstall Garage cluster
 */

import { Wizard } from "./src/wizard/index.ts";
import { runTUI } from "./src/tui/main.ts";
import { bold, blue, red, cyan, yellow } from "@std/fmt/colors";
import { Select } from "@cliffy/prompt";
import figlet from "npm:figlet@1.7.0";

const VERSION = "1.0.0";

// The deno_tui-based UI has known rendering reliability issues (panes that
// render blank or with corrupted text after being hidden and re-shown), and
// it has no bucket/key admin screen at all. The prompt-driven wizard below
// is the default until those are resolved; opt into the TUI explicitly.
function shouldRunTUI(): boolean {
  if (Deno.env.get("GARAGE_USE_TUI") === "1") {
    return true;
  }

  if (Deno.args.includes("--tui")) {
    return true;
  }

  return false;
}

function printDeprecationNotice() {
  console.log(yellow(bold("  ⚠ DEPRECATED")) + yellow(": this Deno wizard gets fixes only, no new features."));
  console.log(yellow("    Use garage-tui for new clusters: https://github.com/miha42-github/garage-installer/releases/latest"));
  console.log(yellow("    garage-tui can already monitor and manage the clusters this wizard installed."));
  console.log();
}

async function runLegacyCLI() {
  // Display banner
  console.clear();

  const banner = figlet.textSync("GARAGE", {
    font: "Standard",
  });

  console.log(cyan(banner));
  console.log(bold(blue("  Cluster Installer v" + VERSION)));
  console.log("  S3-Compatible Object Storage for Your Infrastructure");
  console.log();
  printDeprecationNotice();

  const wizard = new Wizard();

  // Check if uninstall mode was requested via command line
  if (Deno.args.includes("uninstall") || Deno.args.includes("remove")) {
    await wizard.runUninstall();
    return;
  }

  // Ask user what they want to do
  const action = await Select.prompt({
    message: "What would you like to do?",
    options: [
      { name: "Install Garage cluster", value: "install" },
      { name: "Bucket & Key Admin", value: "admin" },
      { name: "Validate existing cluster", value: "validate" },
      { name: "Health report only", value: "health" },
      { name: "Uninstall Garage cluster", value: "uninstall" },
    ],
  });

  if (action === "uninstall") {
    await wizard.runUninstall();
  } else if (action === "validate") {
    await wizard.runValidation();
  } else if (action === "health") {
    await wizard.runHealthReport();
  } else if (action === "admin") {
    await wizard.runBucketAdmin();
  } else {
    await wizard.run();
  }
}

async function main() {
  try {
    if (shouldRunTUI()) {
      await runTUI();
    } else {
      // TUI mode handles its own SIGINT via tui.dispatch(); only register
      // the legacy handler when running the prompt-driven wizard.
      Deno.addSignalListener("SIGINT", () => {
        console.log(red("\n\nInstallation cancelled by user."));
        Deno.exit(130);
      });
      await runLegacyCLI();
    }
  } catch (error) {
    const err = error instanceof Error ? error : new Error(String(error));
    console.error(red("\n✖ Fatal error:"), err.message);
    Deno.exit(1);
  }
}

if (import.meta.main) {
  await main();
}
