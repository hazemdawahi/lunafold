import { addsAndSignsIn, aLongList, anOldHub, aServerThatLacksIt, byKeyboard, changesAndChangesBack, itsServerGoesOff, notReadyThere, onAServerThatIsOff, saysWhatWentWrong, signsInForAServer, signsInOnTheWay, startsFromItsPage, startsWithIt, theOldOneIsStillThere, trustNamesTheAgent, whenThisReplyEnds } from "./agents-cases.ts";
import { test } from "./fixtures.ts";

test.use({ ourSessions: true });

// Any agent switched on, at laptop size, 1440x900. The Playwright project "chromium-laptop" runs this file; agents.spec.ts
// has the phone, and the same size in WebKit.

test("laptop: an agent is added, installed and signed in to, and turns to Ready by itself", async ({ page, mock, authenticator: _ }) => {
  await addsAndSignsIn(page, mock);
});

test("laptop: the sign-in of a server opens on a computer or is a line for its console, and Remove asks once", async ({ page, mock, authenticator: _ }) => {
  await signsInForAServer(page, mock);
});

test("laptop: what went wrong with an agent is one sentence", async ({ page, mock, authenticator: _ }) => {
  await saysWhatWentWrong(page, mock);
});

test("laptop: forty agents, a search without a result, a long name, and a name that looks like another", async ({ page, mock }) => {
  await aLongList(page, mock);
});

test("laptop: the keyboard reaches all of an agent's page", async ({ page, mock, browserName }) => {
  await byKeyboard(page, mock, browserName);
});

test("laptop: a session starts with another agent, and no pick changes another", async ({ page, mock }) => {
  await startsWithIt(page, mock);
});

test("laptop: an agent's own page starts a session with it", async ({ page, mock }) => {
  await startsFromItsPage(page, mock);
});

test("laptop: an agent that is not signed in on the picked machine says so, and where to go", async ({ page, mock }) => {
  await notReadyThere(page, mock);
});

test("laptop: the question about a folder's commands names the agent", async ({ page, mock, authenticator: _ }) => {
  await trustNamesTheAgent(page, mock);
});

test("laptop: another agent goes on with a conversation, on one page, and the first one comes back", async ({ page, mock }) => {
  test.slow();
  await changesAndChangesBack(page, mock);
});

test("laptop: a change waits for the reply to end, and can be taken back", async ({ page, mock }) => {
  await whenThisReplyEnds(page, mock);
});

test("laptop: a change that failed says why, and the first agent is still there", async ({ page, mock }) => {
  await theOldOneIsStillThere(page, mock);
});

test("laptop: the sign-in that a change needs stands in its question", async ({ page, mock }) => {
  await signsInOnTheWay(page, mock);
});

test("laptop: a server that is off starts for the change, and gets the agent that it lacks", async ({ page, mock, authenticator: _ }) => {
  await onAServerThatIsOff(page, mock);
});

test("laptop: a change stays when its server goes off, and one tap starts that", async ({ page, mock, authenticator: _ }) => {
  await itsServerGoesOff(page, mock);
});

test("laptop: a session can start with an agent on a server that is off and lacks it", async ({ page, mock }) => {
  await aServerThatLacksIt(page, mock);
});

test("laptop: a hub that knows no other agents: all as before", async ({ page, mock }) => {
  await anOldHub(page, mock);
});
